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
	"strings"

	"github.com/FerretDB/wire"
	"github.com/FerretDB/wire/wirebson"
	mongobson "go.mongodb.org/mongo-driver/v2/bson"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

func rewriteDocumentDBSearchIndexes(msg *wire.OpMsg, version DocumentDBVersion) (*wire.OpMsg, []string, error) {
	request := mongobson.Raw(msg.Section0Raw())
	command, err := request.IndexErr(0)
	if err != nil {
		return nil, nil, err
	}
	if command.Key() != "createSearchIndexes" {
		return msg, nil, nil
	}
	if _, err := msg.DocumentRaw(); err != nil {
		return nil, nil, err
	}
	collection, ok := command.Value().StringValueOK()
	if !ok || collection == "" {
		return nil, nil, fmt.Errorf("createSearchIndexes requires a collection name")
	}
	rawIndexes, ok := request.Lookup("indexes").ArrayOK()
	if !ok {
		return nil, nil, fmt.Errorf("indexes must be an array of vector search definitions")
	}
	indexes, err := rawIndexes.Values()
	if err != nil {
		return nil, nil, err
	}
	if len(indexes) == 0 {
		return nil, nil, fmt.Errorf("indexes must contain at least one vector search definition")
	}

	converted := make(mongobson.A, 0, len(indexes))
	names := make([]string, 0, len(indexes))
	seen := make(map[string]bool, len(indexes))
	for _, value := range indexes {
		raw, ok := value.DocumentOK()
		if !ok {
			return nil, nil, fmt.Errorf("search index specifications must be documents")
		}
		decoded, err := wirebson.RawDocument(raw).Decode()
		if err != nil {
			return nil, nil, err
		}
		spec, err := bson.ToDocument(decoded)
		if err != nil {
			return nil, nil, err
		}
		index, name, err := documentDBVectorIndex(spec, version)
		if err != nil {
			return nil, nil, err
		}
		if seen[name] {
			return nil, nil, fmt.Errorf("duplicate vector index name %q", name)
		}
		seen[name] = true
		names = append(names, name)
		converted = append(converted, index)
	}
	fields, err := request.Elements()
	if err != nil {
		return nil, nil, err
	}
	result := mongobson.D{{Key: "createIndexes", Value: collection}}
	for _, field := range fields[1:] {
		var value any = field.Value()
		if field.Key() == "indexes" {
			value = converted
		}
		result = append(result, mongobson.E{Key: field.Key(), Value: value})
	}
	raw, err := mongobson.Marshal(result)
	if err != nil {
		return nil, nil, err
	}
	rewritten, err := wire.NewOpMsg(wirebson.RawDocument(raw))
	if err != nil {
		return nil, nil, err
	}
	rewritten.Flags = msg.Flags &^ wire.OpMsgFlags(wire.OpMsgChecksumPresent)
	return rewritten, names, nil
}

func documentDBVectorIndex(spec *types.Document, version DocumentDBVersion) (mongobson.D, string, error) {
	for _, key := range spec.Keys() {
		switch key {
		case "name", "type", "definition":
		default:
			return nil, "", fmt.Errorf("unknown search index option %q", key)
		}
	}
	kind, _ := spec.Get("type")
	if kind != "vectorSearch" {
		return nil, "", fmt.Errorf("DocumentDB translation requires a vectorSearch index")
	}
	name, err := common.GetOptionalParam(spec, "name", "default")
	if err != nil || name == "" || strings.ContainsRune(name, 0) || len(name) > 255 {
		return nil, "", fmt.Errorf("invalid vector index name")
	}
	definition, err := common.GetRequiredParam[*types.Document](spec, "definition")
	if err != nil {
		return nil, "", err
	}
	fields, err := common.GetRequiredParam[*types.Array](definition, "fields")
	if err != nil || definition.Len() != 1 || fields.Len() != 1 {
		return nil, "", fmt.Errorf("DocumentDB requires one vector field without filter fields")
	}
	fieldValue, _ := fields.Get(0)
	field, ok := fieldValue.(*types.Document)
	if !ok {
		return nil, "", fmt.Errorf("vector field must be a document")
	}
	kind, _ = field.Get("type")
	if kind != "vector" {
		return nil, "", fmt.Errorf("DocumentDB requires one field of type vector")
	}
	for _, key := range field.Keys() {
		switch key {
		case "type", "path", "numDimensions", "similarity", "indexingMethod", "quantization":
		default:
			return nil, "", fmt.Errorf("unknown vector field option %q", key)
		}
	}
	method, err := common.GetOptionalParam(field, "indexingMethod", "hnsw")
	if err != nil || method != "hnsw" {
		return nil, "", fmt.Errorf("DocumentDB translation requires HNSW indexing")
	}
	quantization, err := common.GetOptionalParam(field, "quantization", "none")
	if err != nil || quantization != "none" {
		return nil, "", fmt.Errorf("DocumentDB translation does not support quantization")
	}
	path, err := common.GetRequiredParam[string](field, "path")
	if err != nil {
		return nil, "", err
	}
	if _, err := types.NewPathFromString(path); err != nil || strings.HasPrefix(path, "$") {
		return nil, "", fmt.Errorf("invalid vector field path")
	}
	rawDimensions, _ := field.Get("numDimensions")
	dimensions, err := handlerparams.GetWholeNumberParam(rawDimensions)
	if err != nil || dimensions < 1 || dimensions > 2000 {
		return nil, "", fmt.Errorf("DocumentDB HNSW requires 1 to 2000 dimensions")
	}
	metric, err := common.GetRequiredParam[string](field, "similarity")
	if err != nil {
		return nil, "", err
	}
	switch metric {
	case "cosine":
	case "dotProduct", "euclidean":
		if version == DocumentDB5 {
			return nil, "", fmt.Errorf("DocumentDB 5.0 translation requires cosine similarity")
		}
	default:
		return nil, "", fmt.Errorf("unknown vector similarity %q", metric)
	}
	return mongobson.D{
		{Key: "name", Value: name},
		{Key: "key", Value: mongobson.D{{Key: path, Value: "vector"}}},
		{Key: "vectorOptions", Value: mongobson.D{
			{Key: "type", Value: "hnsw"}, {Key: "dimensions", Value: int32(dimensions)}, {Key: "similarity", Value: metric},
		}},
	}, name, nil
}

func documentDBSearchIndexReply(header *wire.MsgHeader, body wire.MsgBody, names []string) (*wire.MsgHeader, wire.MsgBody, error) {
	msg, ok := body.(*wire.OpMsg)
	if !ok || len(names) == 0 {
		return header, body, nil
	}
	reply := mongobson.Raw(msg.Section0Raw())
	if ok, _ := reply.Lookup("ok").AsInt64OK(); ok != 1 {
		return header, body, nil
	}
	created := make(mongobson.A, 0, len(names))
	for _, name := range names {
		created = append(created, mongobson.D{{Key: "name", Value: name}})
	}
	fields, err := reply.Elements()
	if err != nil {
		return nil, nil, err
	}
	result := mongobson.D{{Key: "indexesCreated", Value: created}}
	for _, field := range fields {
		result = append(result, mongobson.E{Key: field.Key(), Value: field.Value()})
	}
	raw, err := mongobson.Marshal(result)
	if err != nil {
		return nil, nil, err
	}
	rewritten, err := wire.NewOpMsg(wirebson.RawDocument(raw))
	if err != nil {
		return nil, nil, err
	}
	rewritten.Flags = msg.Flags &^ wire.OpMsgFlags(wire.OpMsgChecksumPresent)
	updated := *header
	updated.MessageLength = int32(wire.MsgHeaderLen + rewritten.Size())
	return &updated, rewritten, nil
}
