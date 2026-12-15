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

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func newPipelineLookup(spec *types.Document, from string) (*Lookup, error) {
	bad := func(message string) error {
		return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented, message, "$lookup (stage)")
	}
	for _, key := range spec.Keys() {
		switch key {
		case "from", "as", "let", "pipeline", "localField", "foreignField":
		default:
			return nil, bad("Unsupported $lookup option for a pipeline: " + key)
		}
	}

	raw, err := common.GetRequiredParam[*types.Array](spec, "pipeline")
	if err != nil {
		return nil, err
	}
	pipeline := make([]any, raw.Len())
	nested := make([]*Lookup, raw.Len())
	for i := range pipeline {
		value := must.NotFail(raw.Get(i))
		stage, ok := value.(*types.Document)
		if !ok || stage.Len() != 1 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrStageInvalid,
				"$lookup pipeline stages must contain exactly one field", "$lookup (stage)")
		}
		switch stage.Command() {
		case "$geoNear":
			if i != 0 {
				return nil, bad("$geoNear must be first in a $lookup pipeline")
			}
			if _, err := common.GetRequiredParam[*types.Document](stage, "$geoNear"); err != nil {
				return nil, err
			}
		case "$lookup":
			child, err := newLookup(stage)
			if err != nil {
				return nil, err
			}
			nested[i] = child.(*Lookup)
		case "$graphLookup":
			if _, err := newGraphLookup(stage); err != nil {
				return nil, err
			}
		case "$match", "$limit", "$skip", "$sort", "$project", "$addFields", "$set", "$unset", "$group", "$count",
			"$unwind", "$replaceRoot", "$replaceWith", "$sample", "$sortByCount", "$fill", "$densify", "$setWindowFields":
		default:
			return nil, bad(fmt.Sprintf("Stage %s is unavailable in a $lookup pipeline", stage.Command()))
		}
		pipeline[i] = stage
	}

	var bindings *types.Document
	if spec.Has("let") {
		bindings, err = common.GetRequiredParam[*types.Document](spec, "let")
		if err != nil {
			return nil, err
		}
	}
	as, err := getRequiredStringField(spec, "as")
	if err != nil {
		return nil, err
	}
	path, err := types.NewPathFromString(as)
	if err != nil || as == "" {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
			"$lookup requires a valid as field path", "$lookup (stage)")
	}
	lookup := &Lookup{from: from, outputPath: path, pipeline: pipeline, nested: nested, bindings: bindings}
	if spec.Has("localField") || spec.Has("foreignField") {
		lookup.localField, err = getRequiredStringField(spec, "localField")
		if err != nil {
			return nil, err
		}
		lookup.foreignField, err = getRequiredStringField(spec, "foreignField")
		if err != nil {
			return nil, err
		}
		if lookup.localField == "" || lookup.foreignField == "" {
			return nil, bad("$lookup equality fields must be nonempty")
		}
		lookup.equality = true
	}
	return lookup, nil
}

func (l *Lookup) processLookupPipeline(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser) types.DocumentsIterator {
	result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		key, doc, err := input.Next()
		if err != nil {
			return key, nil, err
		}

		matches, err := l.runLookupPipeline(ctx, doc)
		if err != nil {
			return key, nil, err
		}
		array := types.MakeArray(len(matches))
		for _, match := range matches {
			array.Append(match)
		}
		output := doc.DeepCopy()
		if err := output.SetByPath(l.outputPath, array); err != nil {
			return key, nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, err.Error(), "$lookup (stage)")
		}
		return key, output, nil
	})
	closer.Add(result)
	return result
}

func (l *Lookup) runLookupPipeline(ctx context.Context, doc *types.Document) ([]*types.Document, error) {
	vars, err := operators.LookupBindings(l.bindings, l.inherited, doc)
	if err != nil {
		return nil, err
	}
	pipeline := append([]any(nil), l.pipeline...)
	if _, err = resolveGeoNearPipeline(pipeline, vars); err != nil {
		return nil, err
	}

	closer := iterator.NewMultiCloser()
	defer closer.Close()

	matchesEquality := func(foreign *types.Document) bool {
		localValue, hasLocal := getFieldValue(doc, l.localField)
		foreignValue, hasForeign := getFieldValue(foreign, l.foreignField)
		if !hasLocal {
			localValue = types.Null
		}
		if !hasForeign {
			foreignValue = types.Null
		}
		return valuesMatch(localValue, foreignValue)
	}
	docs := make([]*types.Document, 0, len(l.fromDocs))
	for _, foreign := range l.fromDocs {
		if !l.equality || matchesEquality(foreign) {
			docs = append(docs, foreign.DeepCopy())
		}
	}
	var iter types.DocumentsIterator = iterator.Values(iterator.ForSlice(docs))
	closer.Add(iter)

	for i, value := range pipeline {
		var stage aggregations.Stage
		if child := l.nested[i]; child != nil {
			// Each row gets its own variable scope and shares the prepared,
			// read-only foreign collection snapshot and index metadata.
			scoped := *child
			scoped.inherited = vars
			scoped.graphSource = l.graphSource
			scoped.allowDiskUse = l.allowDiskUse
			stage = &scoped
		} else {
			spec, err := bindLookupStage(value.(*types.Document), vars)
			if err != nil {
				return nil, err
			}
			stage, err = NewStage(spec)
			if err != nil {
				return nil, err
			}
		}
		switch s := stage.(type) {
		case *geoNear:
			if err := s.selectIndex(l.geoIndexes); err != nil {
				return nil, err
			}
		case *graphLookup:
			s.open = l.graphSource
			s.allowDiskUse = l.allowDiskUse
		}
		iter, err = stage.Process(ctx, iter, closer)
		if err != nil {
			return nil, err
		}
	}
	return iterator.ConsumeValues(iter)
}

// bindLookupStage rewrites only slots that use aggregation expressions.
func bindLookupStage(stage, vars *types.Document) (*types.Document, error) {
	name := stage.Command()
	spec := must.NotFail(stage.Get(name))
	var bound any
	var err error
	switch name {
	case "$match":
		filter, ok := spec.(*types.Document)
		if !ok {
			return stage, nil
		}
		bound, err = bindLookupFilter(filter, vars)

	case "$replaceWith", "$sortByCount":
		bound, err = operators.BindLookupExpression(spec, vars)

	case "$project", "$addFields", "$set", "$group", "$replaceRoot":
		fields, ok := spec.(*types.Document)
		if !ok {
			return stage, nil
		}
		replacement := types.MakeDocument(fields.Len())
		for _, key := range fields.Keys() {
			expr := must.NotFail(fields.Get(key))
			if name != "$replaceRoot" || key == "newRoot" {
				expr, err = operators.BindLookupExpression(expr, vars)
				if err != nil {
					return nil, err
				}
			}
			replacement.Set(key, expr)
		}
		bound = replacement

	case "$graphLookup":
		fields, ok := spec.(*types.Document)
		if !ok {
			return stage, nil
		}
		replacement := fields.DeepCopy()
		err = bindLookupFields(replacement, vars, "startWith")
		bound = replacement

	case "$fill", "$setWindowFields":
		fields, ok := spec.(*types.Document)
		if !ok {
			return stage, nil
		}
		bound, err = bindLookupPartitionedStage(fields, vars, name == "$fill")

	default:
		return stage, nil
	}
	if err != nil {
		return nil, err
	}
	return types.NewDocument(name, bound)
}

// bindLookupPartitionedStage binds partition keys and output expressions while
// preserving sort directions, fill methods, shift offsets, and window bounds.
func bindLookupPartitionedStage(fields, vars *types.Document, fill bool) (*types.Document, error) {
	result := fields.DeepCopy()
	if err := bindLookupFields(result, vars, "partitionBy"); err != nil {
		return nil, err
	}
	output, _ := result.Get("output")
	outputs, ok := output.(*types.Document)
	if !ok {
		return result, nil
	}

	for _, key := range outputs.Keys() {
		value := must.NotFail(outputs.Get(key))
		spec, ok := value.(*types.Document)
		if !ok {
			continue
		}
		if fill {
			if err := bindLookupFields(spec, vars, "value"); err != nil {
				return nil, err
			}
			continue
		}
		for _, operator := range spec.Keys() {
			switch {
			case operator == "$shift":
				config := must.NotFail(spec.Get(operator))
				if shift, ok := config.(*types.Document); ok {
					if err := bindLookupFields(shift, vars, "output"); err != nil {
						return nil, err
					}
					if fallback, err := shift.Get("default"); err == nil {
						if _, err := operators.EvaluateConstant(fallback, types.MakeDocument(0)); err != nil {
							return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrFailedToParse,
								"$shift default expression must yield a constant value", "$setWindowFields (stage)")
						}
					}
				}
			case isAccumulatorWindowOperator(operator) && operator != "$count":
				if err := bindLookupFields(spec, vars, operator); err != nil {
					return nil, err
				}
			}
		}
	}
	return result, nil
}

func bindLookupFields(doc, vars *types.Document, keys ...string) error {
	for _, key := range keys {
		value, err := doc.Get(key)
		if err != nil {
			continue
		}
		bound, err := operators.BindLookupExpression(value, vars)
		if err != nil {
			return err
		}
		doc.Set(key, bound)
	}
	return nil
}

// bindLookupFilter rewrites expressions in query predicates without touching
// literal values in ordinary field comparisons.
func bindLookupFilter(filter, vars *types.Document) (*types.Document, error) {
	result := types.MakeDocument(filter.Len())
	for _, key := range filter.Keys() {
		value := must.NotFail(filter.Get(key))
		switch key {
		case "$expr":
			bound, err := operators.BindLookupExpression(value, vars)
			if err != nil {
				return nil, err
			}
			value = bound
		case "$and", "$or", "$nor":
			if clauses, ok := value.(*types.Array); ok {
				bound := types.MakeArray(clauses.Len())
				for i := 0; i < clauses.Len(); i++ {
					clause := must.NotFail(clauses.Get(i))
					if predicate, ok := clause.(*types.Document); ok {
						var err error
						clause, err = bindLookupFilter(predicate, vars)
						if err != nil {
							return nil, err
						}
					}
					bound.Append(clause)
				}
				value = bound
			}
		}
		result.Set(key, value)
	}
	return result, nil
}
