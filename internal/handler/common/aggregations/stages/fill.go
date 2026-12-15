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
	"math"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type fill struct {
	partitionBy     any
	partitionFields []types.Path
	sortBy          *types.Document
	outputs         []fillOutput
	linear          bool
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
			f.partitionFields = append(f.partitionFields, path)
		}
	}

	if spec.Has("sortBy") {
		sortBy, err := common.GetRequiredParam[*types.Document](spec, "sortBy")
		if err != nil {
			return nil, err
		}
		f.sortBy, err = common.ValidateSortDocument(sortBy)
		if err != nil {
			return nil, err
		}
	}

	output, err := common.GetRequiredParam[*types.Document](spec, "output")
	if err != nil {
		return nil, err
	}
	for _, name := range output.Keys() {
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
			out.value, _ = options.Get("value")
		case "method":
			out.method, err = common.GetRequiredParam[string](options, "method")
			if err != nil {
				return nil, err
			}
			if out.method != "linear" && out.method != "locf" {
				return nil, fillError("method must be linear or locf")
			}
			if f.sortBy.Len() == 0 {
				return nil, fillError("sortBy is required when using a fill method")
			}
			if out.method == "linear" {
				if f.sortBy.Len() != 1 {
					return nil, fillError("linear fill requires exactly one sort field")
				}
				f.linear = true
			}
		default:
			return nil, fillError("Each output field requires a value or method")
		}
		f.outputs = append(f.outputs, out)
	}
	return f, nil
}

func fillPath(field string) (types.Path, error) {
	path, err := types.NewPathFromString(field)
	if err != nil || field == "" || strings.HasPrefix(field, "$") {
		return path, fillError("Invalid $fill field path")
	}
	return path, nil
}

func (f *fill) partitionKey(doc *types.Document) (any, error) {
	if f.partitionBy != nil {
		key, found, err := evaluateExpressionValue(f.partitionBy, doc)
		if err != nil {
			return nil, err
		}
		if found {
			return key, nil
		}
		return types.Null, nil
	}
	if len(f.partitionFields) == 0 {
		return types.Null, nil
	}

	key := types.MakeArray(len(f.partitionFields))
	for _, path := range f.partitionFields {
		value := fillField(doc, path)
		key.Append(value)
	}
	return key, nil
}

func fillField(doc *types.Document, path types.Path) any {
	value, err := doc.GetByPath(path)
	if err != nil {
		return types.Null
	}
	return value
}

func (f *fill) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	docs, err := iterator.ConsumeValues(iter)
	if err != nil {
		return nil, err
	}
	partitions, err := partitionDocuments(docs, f.partitionKey)
	if err != nil {
		return nil, err
	}
	results := make([]*types.Document, 0, len(docs))
	for _, partition := range partitions {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if f.sortBy.Len() != 0 {
			if err = common.SortDocuments(partition, f.sortBy); err != nil {
				return nil, err
			}
		}
		if f.linear {
			keys := f.sortBy.Keys()
			for i := 1; i < len(partition); i++ {
				if sameSortKey(partition[i-1], partition[i], keys) {
					return nil, fillError("linear fill requires unique sort values within each partition")
				}
			}
		}

		start := len(results)
		for _, doc := range partition {
			results = append(results, doc.DeepCopy())
		}
		for _, output := range f.outputs {
			if err = output.apply(ctx, partition, results[start:]); err != nil {
				return nil, err
			}
		}
	}
	result := iterator.Values(iterator.ForSlice(results))
	closer.Add(result)
	return result, nil
}

func (o *fillOutput) apply(ctx context.Context, partition, results []*types.Document) error {
	var previous any = types.Null
	var leftValue float64
	leftIndex := -1

	for i, doc := range partition {
		if err := ctx.Err(); err != nil {
			return err
		}
		value := fillField(doc, o.path)
		if _, null := value.(types.NullType); !null {
			previous = value
			if o.method == "linear" {
				number, ok := toFloat64(value)
				if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
					return fillError("linear fill requires finite numeric values")
				}
				if leftIndex != -1 {
					for j := leftIndex + 1; j < i; j++ {
						fraction := float64(j-leftIndex) / float64(i-leftIndex)
						if err := setFillValue(results[j], o.path, (1-fraction)*leftValue+fraction*number); err != nil {
							return err
						}
					}
				}
				leftIndex, leftValue = i, number
			}
			continue
		}

		switch o.method {
		case "locf":
			value = previous
		case "linear":
			value = types.Null
		default:
			computed, found, err := evaluateExpressionValue(o.value, doc)
			if err != nil {
				return err
			}
			if !found {
				continue
			}
			value = computed
		}
		if err := setFillValue(results[i], o.path, value); err != nil {
			return err
		}
	}
	return nil
}

func setFillValue(doc *types.Document, path types.Path, value any) error {
	if err := doc.SetByPath(path, value); err != nil {
		return fillError(err.Error())
	}
	return nil
}

var _ aggregations.Stage = (*fill)(nil)
