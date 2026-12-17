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

// Package stages provides aggregation stages.
package stages

import (
	"context"
	"fmt"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

// newStageFunc is a type for a function that creates a new aggregation stage.
type newStageFunc func(context.Context, *types.Document) (aggregations.Stage, error)

// simpleStage adapts constructors that only parse their own stage arguments.
func simpleStage(parse func(*types.Document) (aggregations.Stage, error)) newStageFunc {
	return func(_ context.Context, stage *types.Document) (aggregations.Stage, error) { return parse(stage) }
}

// Stages maps all supported aggregation Stages.
var Stages = map[string]newStageFunc{
	// sorted alphabetically
	"$addFields":       simpleStage(newAddFields),
	"$collStats":       simpleStage(newCollStats),
	"$count":           simpleStage(newCount),
	"$densify":         simpleStage(newDensify),
	"$fill":            simpleStage(newFill),
	"$geoNear":         simpleStage(newGeoNear),
	"$graphLookup":     simpleStage(newGraphLookup),
	"$group":           newGroup,
	"$limit":           simpleStage(newLimit),
	"$lookup":          simpleStage(newLookup),
	"$match":           simpleStage(newMatch),
	"$project":         simpleStage(newProject),
	"$redact":          simpleStage(newRedact),
	"$replaceRoot":     simpleStage(newReplaceRoot),
	"$replaceWith":     simpleStage(newReplaceWith),
	"$sample":          simpleStage(newSample),
	"$score":           simpleStage(newScore),
	"$search":          simpleStage(newSearch),
	"$searchMeta":      simpleStage(newSearch),
	"$set":             simpleStage(newSet),
	"$setWindowFields": simpleStage(newSetWindowFields),
	"$skip":            simpleStage(newSkip),
	"$sort":            simpleStage(newSort),
	"$sortByCount":     newSortByCount,
	"$unset":           simpleStage(newUnset),
	"$unwind":          simpleStage(newUnwind),
	"$vectorSearch":    simpleStage(newVectorSearch),
	// please keep sorted alphabetically
}

// unsupportedStages lists recognized stages without a generic constructor.
// The aggregate command handles some of these stages directly.
var unsupportedStages = map[string]struct{}{
	// sorted alphabetically
	"$changeStream":                {},
	"$changeStreamSplitLargeEvent": {},
	"$currentOp":                   {},
	"$documents":                   {},
	"$indexStats":                  {},
	"$listLocalSessions":           {},
	"$listSearchIndexes":           {},
	"$listSessions":                {},
	"$merge":                       {},
	"$out":                         {},
	"$planCacheStats":              {},
	"$sharedDataDistribution":      {},
	// please keep sorted alphabetically
}

// NewStage creates a new aggregation stage.
func NewStage(stage *types.Document) (aggregations.Stage, error) {
	return NewStageContext(context.Background(), stage)
}

// NewStageContext passes operation cancellation into nested stage preparation.
func NewStageContext(ctx context.Context, stage *types.Document) (aggregations.Stage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateStageShape(stage); err != nil {
		return nil, err
	}

	name := stage.Command()

	f, supported := Stages[name]
	_, unsupported := unsupportedStages[name]

	switch {
	case supported && unsupported:
		panic(fmt.Sprintf("stage %q is in both `stages` and `unsupportedStages`", name))

	case supported && !unsupported:
		return f(ctx, stage)

	case !supported && unsupported:
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrNotImplemented,
			fmt.Sprintf("`aggregate` stage %q is not implemented yet", name),
			name+" (stage)", // to differentiate update operator $set from aggregation stage $set, etc
		)

	case !supported && !unsupported:
		return nil, unrecognizedStage(name)
	}

	panic("not reached")
}

func validateStageShape(stage *types.Document) error {
	if stage.Len() != 1 {
		return handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrStageInvalid,
			"A pipeline stage specification object must contain exactly one field.",
			"aggregate",
		)
	}
	return nil
}

func unrecognizedStage(name string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(
		handlererrors.ErrUnrecognizedPipelineStage,
		fmt.Sprintf("Unrecognized pipeline stage name: '%s'", name),
		name+" (stage)",
	)
}
