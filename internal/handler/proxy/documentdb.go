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
	"slices"

	"github.com/FerretDB/wire"
	"github.com/FerretDB/wire/wirebson"
	mongobson "go.mongodb.org/mongo-driver/v2/bson"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/vector"
)

// DocumentDBVersion selects the upstream vector query adaptation.
type DocumentDBVersion uint8

const (
	// DocumentDB5 uses the classic nested HNSW search stage.
	DocumentDB5 DocumentDBVersion = 5
	// DocumentDB8 keeps the native stage and adapts binary vectors.
	DocumentDB8 DocumentDBVersion = 8
)

func rewriteDocumentDBVector(msg *wire.OpMsg, version DocumentDBVersion) (*wire.OpMsg, error) {
	request := mongobson.Raw(msg.Section0Raw())
	command, err := request.IndexErr(0)
	if err != nil {
		return nil, err
	}
	aggregate := request
	switch command.Key() {
	case "aggregate":
	case "explain":
		var ok bool
		aggregate, ok = command.Value().DocumentOK()
		if !ok {
			return msg, nil
		}
		nested, err := aggregate.IndexErr(0)
		if err != nil || nested.Key() != "aggregate" {
			return msg, nil
		}
	default:
		return msg, nil
	}

	raw, err := rewriteDocumentDBVectorPipeline(aggregate, version)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return msg, nil
	}
	if _, err := msg.DocumentRaw(); err != nil {
		return nil, err
	}
	if command.Key() == "explain" {
		raw, err = replaceDocumentDBField(request, "explain", raw)
		if err != nil {
			return nil, err
		}
	}
	reply, err := wire.NewOpMsg(wirebson.RawDocument(raw))
	if err != nil {
		return nil, err
	}
	reply.Flags = msg.Flags &^ wire.OpMsgFlags(wire.OpMsgChecksumPresent)
	return reply, nil
}

// rewriteDocumentDBVectorPipeline returns nil when the aggregate is forwarded unchanged.
func rewriteDocumentDBVectorPipeline(request mongobson.Raw, version DocumentDBVersion) (mongobson.Raw, error) {
	pipeline, ok := request.Lookup("pipeline").ArrayOK()
	if !ok {
		return nil, nil
	}
	stages, err := pipeline.Values()
	if err != nil {
		return nil, err
	}

	var replacement mongobson.Raw
	for i, value := range stages {
		stage, ok := value.DocumentOK()
		if !ok {
			continue
		}
		rawSpec, err := stage.LookupErr("$vectorSearch")
		if err != nil {
			classic, err := rewriteClassicBinaryVector(stage)
			if err != nil {
				return nil, err
			}
			if classic != nil {
				fields, err := stage.Elements()
				if err != nil {
					return nil, err
				}
				if i != 0 || len(fields) != 1 {
					return nil, fmt.Errorf("$search.vectorSearch must be a standalone first stage")
				}
				replacement = classic
			}
			continue
		}
		spec, ok := rawSpec.DocumentOK()
		if !ok {
			if version == DocumentDB8 {
				continue
			}
			return nil, fmt.Errorf("$vectorSearch must be an object")
		}
		var vectorData []byte
		if version == DocumentDB8 {
			subtype, data, ok := spec.Lookup("queryVector").BinaryOK()
			if !ok || subtype != byte(types.BinaryVector) {
				continue
			}
			vectorData = data
		}
		fields, err := stage.Elements()
		if err != nil {
			return nil, err
		}
		if i != 0 || len(fields) != 1 {
			return nil, fmt.Errorf("$vectorSearch must be a standalone first stage")
		}
		if version == DocumentDB5 {
			replacement, err = rewriteClassicVector(spec)
		} else {
			replacement, err = rewriteBinaryQueryVector(spec, vectorData)
		}
		if err != nil {
			return nil, err
		}
	}
	if replacement == nil {
		return nil, nil
	}

	translated := make(mongobson.A, 1, len(stages))
	translated[0] = replacement
	for _, stage := range stages[1:] {
		translated = append(translated, stage)
	}
	return replaceDocumentDBField(request, "pipeline", translated)
}

// replaceDocumentDBField keeps unrelated fields in their original BSON representation.
func replaceDocumentDBField(request mongobson.Raw, name string, replacement any) (mongobson.Raw, error) {
	fields, err := request.Elements()
	if err != nil {
		return nil, err
	}
	result := make(mongobson.D, 0, len(fields))
	for _, field := range fields {
		var value any = field.Value()
		if field.Key() == name {
			value = replacement
		}
		result = append(result, mongobson.E{Key: field.Key(), Value: value})
	}
	return mongobson.Marshal(result)
}

func rewriteClassicVector(specDoc mongobson.Raw) (mongobson.Raw, error) {
	decoded, err := wirebson.RawDocument(specDoc).Decode()
	if err != nil {
		return nil, err
	}
	spec, err := bson.ToDocument(decoded)
	if err != nil {
		return nil, err
	}
	stage, err := documentDB5Stage(spec)
	if err != nil {
		return nil, err
	}
	encoded, err := bson.FromDocument(stage)
	if err != nil {
		return nil, err
	}
	raw, err := encoded.Encode()
	return mongobson.Raw(raw), err
}

func rewriteClassicBinaryVector(stage mongobson.Raw) (mongobson.Raw, error) {
	search, ok := stage.Lookup("$search").DocumentOK()
	if !ok {
		return nil, nil
	}
	spec, ok := search.Lookup("vectorSearch").DocumentOK()
	if !ok {
		return nil, nil
	}
	subtype, data, ok := spec.Lookup("vector").BinaryOK()
	if !ok || subtype != byte(types.BinaryVector) {
		return nil, nil
	}
	options, err := replaceDocumentDBBinaryVector(spec, "vector", data)
	if err != nil {
		return nil, err
	}
	search, err = replaceDocumentDBField(search, "vectorSearch", options)
	if err != nil {
		return nil, err
	}
	return replaceDocumentDBField(stage, "$search", search)
}

func rewriteBinaryQueryVector(spec mongobson.Raw, data []byte) (mongobson.Raw, error) {
	options, err := replaceDocumentDBBinaryVector(spec, "queryVector", data)
	if err != nil {
		return nil, err
	}
	return mongobson.Marshal(mongobson.D{{Key: "$vectorSearch", Value: options}})
}

func replaceDocumentDBBinaryVector(spec mongobson.Raw, key string, data []byte) (mongobson.Raw, error) {
	// DocumentDB can store up to 16,000 dimensions without a vector index.
	// Let the upstream apply its index and query-specific limits.
	components := vector.DecodeWithLimit(types.Binary{Subtype: types.BinaryVector, B: data}, 16000)
	if len(components) == 0 {
		return nil, fmt.Errorf("%s must be a BSON vector of 1 to 16000 finite numbers", key)
	}
	return replaceDocumentDBField(spec, key, components)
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
	if _, err := types.NewPathFromString(field); err != nil {
		return nil, fmt.Errorf("path must be a valid field path: %w", err)
	}
	query, _ := spec.Get("queryVector")
	components := vector.Decode(query)
	// The classic query is routed to a cosine HNSW index, whose dimension
	// limit is lower than the maximum for unindexed DocumentDB vectors.
	if len(components) > 2000 || !slices.ContainsFunc(components, func(n float64) bool { return n != 0 }) {
		return nil, fmt.Errorf("queryVector must be a nonzero numeric array or BSON vector of 1 to 2000 finite numbers")
	}
	if _, binary := query.(types.Binary); binary {
		array := types.MakeArray(len(components))
		for _, component := range components {
			array.Append(component)
		}
		query = array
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
		"vector", query, "path", field, "similarity", "cosine",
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
