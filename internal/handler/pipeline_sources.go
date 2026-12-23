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

package handler

import (
	"context"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// walkPipelineSources visits actual stage positions only. Expressions and
// literal values can contain documents that look like pipeline stages.
func walkPipelineSources(ctx context.Context, pipeline *types.Array, visit func(stage, collection string) error) error {
	for i := range pipeline.Len() {
		if err := ctx.Err(); err != nil {
			return err
		}
		stage, ok := must.NotFail(pipeline.Get(i)).(*types.Document)
		if !ok || stage.Len() != 1 {
			continue // the aggregation parser reports malformed stages
		}
		name := stage.Command()
		raw, _ := stage.Get(name)
		fields, _ := raw.(*types.Document)
		var source any
		var branches *types.Document
		switch name {
		case "$lookup", "$graphLookup":
			source, _ = fields.Get("from")
		case "$unionWith":
			source = raw
			if fields != nil {
				source, _ = fields.Get("coll")
			}
		case "$facet":
			branches = fields
		case "$rankFusion", "$scoreFusion":
			value, _ := fields.Get("input")
			input, _ := value.(*types.Document)
			value, _ = input.Get("pipelines")
			branches, _ = value.(*types.Document)
		}
		collection, _ := source.(string)
		if err := visit(name, collection); err != nil {
			return err
		}
		if name == "$lookup" || name == "$unionWith" {
			value, _ := fields.Get("pipeline")
			if nested, ok := value.(*types.Array); ok {
				if err := walkPipelineSources(ctx, nested, visit); err != nil {
					return err
				}
			}
		}
		for _, key := range branches.Keys() {
			value, _ := branches.Get(key)
			if nested, ok := value.(*types.Array); ok {
				if err := walkPipelineSources(ctx, nested, visit); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// System namespaces remain restricted even with a database-wide read grant.
func authorizeReadSources(ctx context.Context, command *types.Document) error {
	if !common.HasLocalRoleRestrictions(ctx) || diagnosticPipeline(command) {
		return nil
	}
	check := func(stage, collection string) error {
		if strings.HasPrefix(collection, "system.") {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "Not authorized to access a system collection")
		}
		return nil
	}
	name := command.Command()
	target, _ := command.Get(name)
	collection, _ := target.(string)
	if err := check(name, collection); err != nil || name != "aggregate" {
		return err
	}
	raw, _ := command.Get("pipeline")
	pipeline, _ := raw.(*types.Array)
	return walkPipelineSources(ctx, pipeline, check)
}

// scopedPipelineSources checks source reads. Terminal write stages check
// destination actions separately before opening the target.
// Preserve a non-nil empty slice for ordinary single-collection pipelines.
func scopedPipelineSources(ctx context.Context, pipeline *types.Array) []string {
	sources := []string{}
	allowed := true
	err := walkPipelineSources(ctx, pipeline, func(stage, collection string) error {
		switch stage {
		case "$lookup", "$graphLookup", "$unionWith":
			sources = append(sources, collection)
		case "$out", "$merge", "$facet", "$rankFusion", "$scoreFusion", "$match", "$bucket", "$bucketAuto", "$geoNear", "$vectorSearch",
			"$search", "$searchMeta", "$sort", "$skip", "$limit", "$count", "$densify", "$unset", "$unwind", "$sample",
			"$project", "$set", "$addFields", "$sortByCount", "$fill", "$replaceRoot", "$replaceWith", "$score", "$redact",
			"$documents", "$setWindowFields", "$group":
		default:
			allowed = false
		}
		return nil
	})
	if err != nil || !allowed {
		return nil
	}
	return sources
}

// pipelineCatalogAction allows only transformations of the metadata itself.
// A later stage must never introduce a document source or a write.
func pipelineCatalogAction(pipeline *types.Array) string {
	if pipeline.Len() == 0 {
		return ""
	}
	raw, _ := pipeline.Get(0)
	stage, ok := raw.(*types.Document)
	if !ok || stage.Len() != 1 {
		return ""
	}
	switch stage.Command() {
	case "$listSearchIndexes", "$indexStats", "$collStats":
		if diagnosticTransforms(pipeline, 1, true) {
			return stage.Command()[1:]
		}
	}
	return ""
}

// hasScopedRead uses the outer command database even for explain.
func (h *Handler) hasScopedRead(ctx context.Context, db string, doc *types.Document) bool {
	explain := doc.Command() == "explain"
	if explain {
		raw, _ := doc.Get("explain")
		doc, _ = raw.(*types.Document)
		if doc.Len() == 0 {
			return false
		}
	}
	hasAction := func(coll, action string) bool {
		return coll != "" && !strings.HasPrefix(coll, "system.") && !strings.HasPrefix(coll, "$") && common.HasCollectionAction(ctx, db, coll, action)
	}
	canRead := func(coll string) bool { return hasAction(coll, "find") }
	name := doc.Command()
	raw, _ := doc.Get(name)
	coll, _ := raw.(string)
	var sources []string
	switch name {
	case "update", "delete", "findAndModify", "findandmodify":
		return explain && hasScopedWrite(ctx, db, doc)
	case "find", "count", "distinct":
		return canRead(coll)
	case "aggregate":
		if canOpenWatch(ctx, db, doc) {
			return true
		}
		value, _ := doc.Get("pipeline")
		pipeline, ok := value.(*types.Array)
		if !ok {
			return false
		}
		if action := pipelineCatalogAction(pipeline); action != "" {
			return hasAction(coll, action)
		}
		if !canRead(coll) {
			return false
		}
		sources = scopedPipelineSources(ctx, pipeline)
	case "getMore":
		id, ok := raw.(int64)
		if !ok || explain {
			return false
		}
		value, _ := doc.Get("collection")
		coll, _ = value.(string)
		c := h.cursors.Get(id)
		if c == nil || c.DB != db || c.Collection != coll {
			return false
		}
		if c.Origin == "aggregate" && c.CatalogAction != "" {
			return hasAction(coll, c.CatalogAction)
		}
		if !canRead(coll) {
			return false
		}
		if c.Origin == "find" {
			return true
		}
		if c.Origin != "aggregate" {
			return false
		}
		sources = c.ReadSources
	default:
		return false
	}
	for _, source := range sources {
		if !canRead(source) {
			return false
		}
	}
	return sources != nil
}
