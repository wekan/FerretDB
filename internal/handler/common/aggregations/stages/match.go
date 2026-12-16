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

	"github.com/FerretDB/FerretDB/internal/backends"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

// match represents $match stage.
type match struct {
	filter    *types.Document
	textIndex *common.TextIndex
}

// newMatch creates a new $match stage.
func newMatch(stage *types.Document) (aggregations.Stage, error) {
	filter, err := parseMatchFilter(stage)
	if err != nil {
		return nil, err
	}
	if err := validateMatch(filter); err != nil {
		return nil, err
	}

	return &match{
		filter: filter,
	}, nil
}

func stageHasTextMatch(stage *types.Document) bool {
	value, _ := stage.Get("$match")
	filter, _ := value.(*types.Document)
	return common.FilterHasText(filter)
}

// ValidateTextMatchPosition requires a text match to start its pipeline.
func ValidateTextMatchPosition(stage *types.Document, first bool) error {
	if !first && (stage.Has("$search") || stage.Has("$searchMeta")) {
		return searchError(stage.Command() + " must be the first stage")
	}
	if !first && stageHasTextMatch(stage) {
		return handlererrors.NewCommandErrorMsg(17313, "$match with $text is only allowed as the first pipeline stage")
	}
	return nil
}

// parseMatchFilter validates query operands without evaluating expressions.
func parseMatchFilter(stage *types.Document) (*types.Document, error) {
	filter, err := common.GetRequiredParam[*types.Document](stage, "$match")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrMatchBadExpression,
			"the match filter must be an expression in an object",
			"$match (stage)",
		)
	}

	if err := common.ValidateMatchFilter(filter); err != nil {
		return nil, err
	}
	return filter, nil
}

// BindTextMatch binds a collection's text metadata to its leading match stage.
func BindTextMatch(ctx context.Context, collection backends.Collection, pipeline []aggregations.Stage) error {
	if len(pipeline) == 0 {
		return nil
	}
	m, ok := pipeline[0].(*match)
	if !ok {
		return nil
	}
	var err error
	m.textIndex, err = common.LoadTextIndex(ctx, collection, m.filter)
	return err
}

func (m *match) bindIndex(ctx context.Context, collection string, list func(context.Context, string) (*backends.ListIndexesResult, error)) error {
	var err error
	m.textIndex, err = common.LoadTextIndexWithLister(ctx, m.filter, func(ctx context.Context) (*backends.ListIndexesResult, error) {
		return list(ctx, collection)
	})
	return err
}

// Process implements Stage interface.
func (m *match) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) { //nolint:lll // for readability
	ctx = common.WithTextIndex(ctx, m.textIndex)
	iter = common.FilterIterator(ctx, iter, closer, m.filter)
	return common.WithTextScores(ctx, iter, closer, m.filter), nil
}

// validateMatch validates $expr field if any.
func validateMatch(filter *types.Document) error {
	if filter.Has("$expr") {
		_, err := operators.NewExpr(filter, "$match (stage)")
		if err != nil {
			return err
		}
	}

	return nil
}

// check interfaces
var (
	_ aggregations.Stage = (*match)(nil)
)
