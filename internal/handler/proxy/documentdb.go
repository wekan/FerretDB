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

package proxy

import (
	"fmt"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

// documentDB5 rewrites a MongoDB vector query to the classic DocumentDB HNSW syntax.
func documentDB5(msg *wire.OpMsg) (*wire.OpMsg, error) {
	doc, err := msg.Section0()
	if err != nil {
		return nil, err
	}
	if doc.Command() != "aggregate" {
		return msg, nil
	}

	request, err := bson.ToDocument(doc)
	if err != nil {
		return nil, err
	}
	value, _ := request.Get("pipeline")
	pipeline, ok := value.(*types.Array)
	if !ok {
		return msg, nil
	}

	changed := false
	for i := 0; i < pipeline.Len(); i++ {
		value, _ := pipeline.Get(i)
		stage, ok := value.(*types.Document)
		if !ok || !stage.Has("$vectorSearch") {
			continue
		}
		if i != 0 || stage.Len() != 1 {
			return nil, fmt.Errorf("$vectorSearch must be a standalone first stage")
		}
		specValue, _ := stage.Get("$vectorSearch")
		spec, ok := specValue.(*types.Document)
		if !ok {
			return nil, fmt.Errorf("$vectorSearch must be an object")
		}
		translated, err := documentDB5Stage(spec)
		if err != nil {
			return nil, err
		}
		if err = pipeline.Set(i, translated); err != nil {
			return nil, err
		}
		changed = true
	}
	if !changed {
		return msg, nil
	}
	encoded, err := bson.FromDocument(request)
	if err != nil {
		return nil, err
	}
	return wire.NewOpMsg(encoded)
}

func documentDB5Stage(spec *types.Document) (*types.Document, error) {
	for _, key := range spec.Keys() {
		switch key {
		case "path", "queryVector", "limit", "index", "exact", "numCandidates":
		default:
			return nil, fmt.Errorf("DocumentDB 5.0 cannot translate $vectorSearch option %q", key)
		}
	}

	if spec.Has("exact") {
		exact, _ := spec.Get("exact")
		if exact != false {
			return nil, fmt.Errorf("DocumentDB 5.0 translation requires an approximate HNSW query")
		}
	}
	index, _ := spec.Get("index")
	name, ok := index.(string)
	if !ok || name == "" {
		return nil, fmt.Errorf("index must name the cosine HNSW index on path")
	}
	path, _ := spec.Get("path")
	field, ok := path.(string)
	if !ok || field == "" {
		return nil, fmt.Errorf("path must be a non-empty string")
	}
	vector, _ := spec.Get("queryVector")
	if array, ok := vector.(*types.Array); !ok || array.Len() == 0 {
		return nil, fmt.Errorf("queryVector must be a non-empty numeric array")
	}
	limitValue, _ := spec.Get("limit")
	limit, err := handlerparams.GetWholeNumberParam(limitValue)
	if err != nil || limit < 1 {
		return nil, fmt.Errorf("limit must be a positive integer")
	}
	candidateValue, _ := spec.Get("numCandidates")
	candidates, err := handlerparams.GetWholeNumberParam(candidateValue)
	if err != nil || candidates < limit || candidates > 1000 {
		return nil, fmt.Errorf("numCandidates must be at least limit and at most 1000")
	}

	options, err := types.NewDocument(
		"vector", vector, "path", field, "similarity", "cosine",
		"k", int32(limit), "efSearch", int32(candidates),
	)
	if err != nil {
		return nil, err
	}
	search, err := types.NewDocument("vectorSearch", options)
	if err != nil {
		return nil, err
	}
	return types.NewDocument("$search", search)
}
