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
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/FerretDB/wire"
	"github.com/FerretDB/wire/wirebson"
	mongobson "go.mongodb.org/mongo-driver/v2/bson"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/stages"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type documentDBIndexListing struct {
	db, collection, name string
	session              mongobson.RawValue
	pipeline             []aggregations.Stage
}

func rewriteDocumentDBIndexListing(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, *documentDBIndexListing, error) {
	doc := mongobson.Raw(msg.Section0Raw())
	command, err := doc.IndexErr(0)
	if err != nil || command.Key() != "aggregate" {
		return msg, nil, nil
	}
	pipeline, ok := doc.Lookup("pipeline").ArrayOK()
	if !ok {
		return msg, nil, nil
	}
	stages, err := pipeline.Values()
	if err != nil || len(stages) == 0 {
		return msg, nil, nil
	}
	first, ok := stages[0].DocumentOK()
	if !ok {
		return msg, nil, nil
	}
	raw, err := first.LookupErr("$listSearchIndexes")
	if err != nil {
		return msg, nil, nil
	}
	fields, err := first.Elements()
	if err != nil || len(fields) != 1 {
		return nil, nil, fmt.Errorf("invalid $listSearchIndexes stage")
	}
	spec, ok := raw.DocumentOK()
	if !ok {
		return nil, nil, fmt.Errorf("$listSearchIndexes options must be a document")
	}
	options, err := spec.Elements()
	if err != nil {
		return nil, nil, err
	}
	list := &documentDBIndexListing{session: doc.Lookup("lsid")}
	for _, option := range options {
		name, ok := option.Value().StringValueOK()
		if option.Key() != "name" || !ok || name == "" || list.name != "" {
			return nil, nil, fmt.Errorf("DocumentDB $listSearchIndexes accepts only an optional index name")
		}
		list.name = name
	}
	list.pipeline, err = compileDocumentDBIndexListingPipeline(ctx, doc, stages[1:])
	if err != nil {
		return nil, nil, err
	}
	list.collection, _ = command.Value().StringValueOK()
	list.db, _ = doc.Lookup("$db").StringValueOK()
	if list.collection == "" || list.db == "" {
		return nil, nil, fmt.Errorf("$listSearchIndexes requires a collection and database name")
	}
	if _, err := doc.LookupErr("autocommit"); err == nil {
		return nil, nil, fmt.Errorf("DocumentDB $listSearchIndexes does not support transactions")
	}
	if _, err := msg.DocumentRaw(); err != nil {
		return nil, nil, err
	}
	result := mongobson.D{
		{Key: "listIndexes", Value: list.collection},
		{Key: "cursor", Value: mongobson.D{{Key: "batchSize", Value: int32(65)}}},
		{Key: "$db", Value: list.db},
	}
	for _, name := range []string{"lsid", "$clusterTime", "$readPreference", "readConcern", "comment", "maxTimeMS"} {
		if value, err := doc.LookupErr(name); err == nil {
			result = append(result, mongobson.E{Key: name, Value: value})
		}
	}
	translated, err := documentDBListingMessage(result)
	if err != nil {
		return nil, nil, err
	}
	translated.Flags = msg.Flags &^ wire.OpMsgFlags(wire.OpMsgChecksumPresent)
	return translated, list, nil
}

// compileDocumentDBIndexListingPipeline permits stages that only need the
// bounded result batch and do not require access to another collection.
func compileDocumentDBIndexListingPipeline(ctx context.Context, command mongobson.Raw, tail []mongobson.RawValue) ([]aggregations.Stage, error) {
	if len(tail) == 0 {
		return nil, nil
	}
	if raw, err := command.LookupErr("collation"); err == nil {
		collation, ok := raw.DocumentOK()
		locale, _ := collation.Lookup("locale").StringValueOK()
		if !ok || locale != "simple" {
			return nil, fmt.Errorf("DocumentDB index listing stages support only simple collation")
		}
	}
	var bindings *types.Document
	if raw, err := command.LookupErr("let"); err == nil {
		var ok bool
		var doc mongobson.Raw
		if doc, ok = raw.DocumentOK(); !ok {
			return nil, fmt.Errorf("let must be a document")
		}
		decoded, err := wirebson.RawDocument(doc).Decode()
		if err != nil {
			return nil, err
		}
		bindings, err = bson.ToDocument(decoded)
		if err != nil {
			return nil, err
		}
	}
	vars, err := operators.ConstantBindingsContext(ctx, bindings)
	if err != nil {
		return nil, err
	}
	scope := map[string]bool{"ROOT": true, "CURRENT": true, "REMOVE": true, "NOW": true}
	for _, name := range vars.Keys() {
		scope[name] = true
	}

	pipeline := make([]any, 0, len(tail))
	for _, raw := range tail {
		doc, ok := raw.DocumentOK()
		if !ok {
			return nil, fmt.Errorf("aggregation stage must be a document")
		}
		decoded, err := wirebson.RawDocument(doc).Decode()
		if err != nil {
			return nil, err
		}
		stage, err := bson.ToDocument(decoded)
		if err != nil {
			return nil, err
		}
		switch stage.Command() {
		case "$match", "$sort", "$project", "$skip", "$limit":
		default:
			return nil, fmt.Errorf("DocumentDB $listSearchIndexes does not support a following %s stage", stage.Command())
		}
		if err := stages.ValidateStageVariables(ctx, stage, scope); err != nil {
			return nil, err
		}
		pipeline = append(pipeline, stage)
	}
	if err := stages.BindPipelineNow(ctx, pipeline, time.Now().UTC().Truncate(time.Millisecond)); err != nil {
		return nil, err
	}
	if err := stages.BindPipelineConstants(ctx, pipeline, vars); err != nil {
		return nil, err
	}
	compiled := make([]aggregations.Stage, 0, len(pipeline))
	for _, stage := range pipeline {
		s, err := stages.NewStageContext(ctx, stage.(*types.Document))
		if err != nil {
			return nil, err
		}
		compiled = append(compiled, s)
	}
	return compiled, nil
}

func (list *documentDBIndexListing) runPipeline(ctx context.Context, results mongobson.A) (mongobson.A, error) {
	if len(list.pipeline) == 0 {
		return results, nil
	}
	docs := make([]*types.Document, 0, len(results))
	for _, spec := range results {
		raw, err := mongobson.Marshal(spec)
		if err != nil {
			return nil, err
		}
		decoded, err := wirebson.RawDocument(raw).Decode()
		if err != nil {
			return nil, err
		}
		doc, err := bson.ToDocument(decoded)
		if err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
	iter := iterator.Values(iterator.ForSlice(docs))
	closer := iterator.NewMultiCloser(iter)
	defer closer.Close()
	filtered, err := aggregations.ProcessPipeline(ctx, iter, closer, list.pipeline)
	if err != nil {
		return nil, err
	}
	out := make(mongobson.A, 0, len(results))
	for {
		_, doc, err := filtered.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		encoded, err := bson.FromDocument(doc)
		if err != nil {
			return nil, err
		}
		raw, err := encoded.Encode()
		if err != nil {
			return nil, err
		}
		out = append(out, mongobson.Raw(raw))
	}
}

func documentDBListingMessage(doc mongobson.D) (*wire.OpMsg, error) {
	data, err := mongobson.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return wire.NewOpMsg(wirebson.RawDocument(data))
}

func (r *Router) documentDBIndexListingReply(ctx context.Context, requestID int32, header *wire.MsgHeader, body wire.MsgBody, list *documentDBIndexListing) (*wire.MsgHeader, wire.MsgBody, error) {
	var results mongobson.A
	for page := 0; page <= 64; page++ {
		msg, ok := body.(*wire.OpMsg)
		if !ok {
			return nil, nil, fmt.Errorf("invalid DocumentDB listIndexes response")
		}
		reply := mongobson.Raw(msg.Section0Raw())
		if success, _ := reply.Lookup("ok").AsInt64OK(); success != 1 {
			return header, body, nil
		}
		cursor, ok := reply.Lookup("cursor").DocumentOK()
		if !ok {
			return nil, nil, fmt.Errorf("DocumentDB listIndexes reply has no cursor")
		}
		key := "nextBatch"
		if page == 0 {
			key = "firstBatch"
		}
		batch, ok := cursor.Lookup(key).ArrayOK()
		if !ok {
			return nil, nil, fmt.Errorf("DocumentDB listIndexes cursor has no %s", key)
		}
		values, err := batch.Values()
		if err != nil {
			return nil, nil, err
		}
		for _, value := range values {
			index, ok := value.DocumentOK()
			if !ok {
				return nil, nil, fmt.Errorf("invalid DocumentDB index definition")
			}
			if spec := list.searchIndex(index); spec != nil {
				results = append(results, spec)
			}
		}
		id, ok := cursor.Lookup("id").Int64OK()
		if !ok || len(results) > 64 {
			return nil, nil, fmt.Errorf("invalid DocumentDB index cursor")
		}
		if id == 0 {
			results, err = list.runPipeline(ctx, results)
			if err != nil {
				res, encodeErr := wire.NewOpMsg(handlererrors.ProtocolError(err).Document())
				if encodeErr != nil {
					return nil, nil, encodeErr
				}
				updated := *header
				updated.MessageLength = int32(wire.MsgHeaderLen + res.Size())
				return &updated, res, nil
			}
			if results == nil {
				results = mongobson.A{}
			}
			final := mongobson.D{
				{Key: "cursor", Value: mongobson.D{
					{Key: "id", Value: int64(0)}, {Key: "ns", Value: list.db + "." + list.collection}, {Key: "firstBatch", Value: results},
				}},
			}
			fields, err := reply.Elements()
			if err != nil {
				return nil, nil, err
			}
			for _, field := range fields {
				if field.Key() != "cursor" {
					final = append(final, mongobson.E{Key: field.Key(), Value: field.Value()})
				}
			}
			res, err := documentDBListingMessage(final)
			if err != nil {
				return nil, nil, err
			}
			updated := *header
			updated.MessageLength = int32(wire.MsgHeaderLen + res.Size())
			return &updated, res, nil
		}
		ns, _ := cursor.Lookup("ns").StringValueOK()
		collection, ok := strings.CutPrefix(ns, list.db+".")
		if !ok || collection == "" {
			return nil, nil, fmt.Errorf("invalid DocumentDB index cursor namespace")
		}
		next := mongobson.D{{Key: "getMore", Value: id}, {Key: "collection", Value: collection}, {Key: "$db", Value: list.db}}
		if list.session.Type != 0 {
			next = append(next, mongobson.E{Key: "lsid", Value: list.session})
		}
		request, err := documentDBListingMessage(next)
		if err != nil {
			return nil, nil, err
		}
		header, body, err = r.Route(ctx, &wire.MsgHeader{
			RequestID: requestID, OpCode: wire.OpCodeMsg, MessageLength: int32(wire.MsgHeaderLen + request.Size()),
		}, request)
		if err != nil {
			return nil, nil, err
		}
	}
	return nil, nil, fmt.Errorf("DocumentDB index cursor exceeded the listing limit")
}

func (list *documentDBIndexListing) searchIndex(index mongobson.Raw) mongobson.D {
	opts, ok := index.Lookup("vectorOptions").DocumentOK()
	name, _ := index.Lookup("name").StringValueOK()
	if !ok || name == "" || list.name != "" && name != list.name {
		return nil
	}
	key, _ := index.Lookup("key").DocumentOK()
	field, err := key.IndexErr(0)
	if err != nil {
		return nil
	}
	kind, _ := field.Value().StringValueOK()
	if kind != "vector" {
		return nil
	}
	definition := mongobson.D{
		{Key: "type", Value: "vector"}, {Key: "path", Value: field.Key()},
	}
	for _, field := range []struct{ from, to string }{
		{"dimensions", "numDimensions"}, {"similarity", "similarity"}, {"type", "indexingMethod"},
	} {
		if value, err := opts.LookupErr(field.from); err == nil {
			definition = append(definition, mongobson.E{Key: field.to, Value: value})
		}
	}
	return mongobson.D{
		{Key: "name", Value: name}, {Key: "type", Value: "vectorSearch"},
		{Key: "latestDefinition", Value: mongobson.D{{Key: "fields", Value: mongobson.A{definition}}}},
	}
}
