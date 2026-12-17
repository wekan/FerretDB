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

// Local grants cover the command database. Foreign reads use that same
// database, so getMore rechecks the grant for every branch on each batch.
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
