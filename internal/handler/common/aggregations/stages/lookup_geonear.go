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
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func newGeoLookup(spec *types.Document, from string) (*Lookup, error) {
	bad := func(message string) error {
		return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented, message, "$lookup (stage)")
	}
	for _, key := range spec.Keys() {
		switch key {
		case "from", "as", "let", "pipeline":
		default:
			return nil, bad("Unsupported $lookup option for a geoNear pipeline: " + key)
		}
	}

	raw, err := common.GetRequiredParam[*types.Array](spec, "pipeline")
	if err != nil {
		return nil, err
	}
	if raw.Len() == 0 {
		return nil, bad("$lookup pipelines must start with $geoNear")
	}
	pipeline := make([]any, raw.Len())
	for i := range pipeline {
		value := must.NotFail(raw.Get(i))
		stage, ok := value.(*types.Document)
		if !ok || stage.Len() != 1 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrStageInvalid,
				"$lookup pipeline stages must contain exactly one field", "$lookup (stage)")
		}
		if i == 0 {
			if stage.Command() != "$geoNear" {
				return nil, bad("$lookup pipelines must start with $geoNear")
			}
			if _, err := common.GetRequiredParam[*types.Document](stage, "$geoNear"); err != nil {
				return nil, err
			}
		} else {
			switch stage.Command() {
			case "$match", "$limit", "$skip", "$sort", "$project", "$addFields", "$set", "$unset", "$group", "$count":
			default:
				return nil, bad(fmt.Sprintf("Stage %s is unavailable in a $lookup geoNear pipeline", stage.Command()))
			}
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
	return &Lookup{from: from, outputPath: path, pipeline: pipeline, bindings: bindings}, nil
}

func (l *Lookup) processGeoLookup(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser) types.DocumentsIterator {
	result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		key, doc, err := input.Next()
		if err != nil {
			return key, nil, err
		}

		matches, err := l.lookupNear(ctx, doc)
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

func (l *Lookup) lookupNear(ctx context.Context, doc *types.Document) ([]*types.Document, error) {
	vars, err := operators.LookupBindings(l.bindings, l.inherited, doc)
	if err != nil {
		return nil, err
	}
	pipeline := append([]any(nil), l.pipeline...)
	if _, err = resolveGeoNearPipeline(pipeline, vars); err != nil {
		return nil, err
	}

	// A fresh iterator and closer are needed for every outer row. geoNear copies
	// its selected documents before downstream stages can mutate them.
	closer := iterator.NewMultiCloser()
	defer closer.Close()
	var iter types.DocumentsIterator = iterator.Values(iterator.ForSlice(l.fromDocs))
	closer.Add(iter)

	for i, value := range pipeline {
		stage, err := NewStage(value.(*types.Document))
		if err != nil {
			return nil, err
		}
		if i == 0 {
			if err := stage.(*geoNear).selectIndex(l.geoIndexes); err != nil {
				return nil, err
			}
		}
		iter, err = stage.Process(ctx, iter, closer)
		if err != nil {
			return nil, err
		}
	}
	return iterator.ConsumeValues(iter)
}
