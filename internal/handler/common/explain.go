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

package common

import (
	"errors"
	"fmt"
	"log/slog"
	"math"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// ExplainParams represents the parameters for the explain command.
type ExplainParams struct {
	DB         string `ferretdb:"$db"`
	Collection string `ferretdb:"collection"`

	Explain *types.Document `ferretdb:"explain"`

	Filter *types.Document `ferretdb:"filter,opt"`
	Sort   *types.Document `ferretdb:"sort,opt"`
	Skip   int64           `ferretdb:"skip,opt"`
	Limit  int64           `ferretdb:"limit,opt"`

	FindAndModify  *FindAndModifyParams `ferretdb:"-"`
	Update         *UpdateParams        `ferretdb:"-"`
	Delete         *DeleteParams        `ferretdb:"-"`
	Count          *CountParams         `ferretdb:"-"`
	DistinctKey    string               `ferretdb:"-"`
	StagesDocs     []any                `ferretdb:"-"`
	Collectionless bool                 `ferretdb:"-"`
	Aggregate      bool                 `ferretdb:"-"`
	Command        *types.Document      `ferretdb:"-"`

	Verbosity string `ferretdb:"verbosity,opt"`
	MaxTimeMS int64  `ferretdb:"maxTimeMS,opt"`

	ApiVersion           string `ferretdb:"apiVersion,ignored"`
	ApiStrict            bool   `ferretdb:"apiStrict,ignored"`
	ApiDeprecationErrors bool   `ferretdb:"apiDeprecationErrors,ignored"`
}

// GetExplainParams returns the parameters for the explain command.
func GetExplainParams(document *types.Document, l *slog.Logger) (*ExplainParams, error) {
	var err error

	var db, collection string

	if db, err = GetRequiredParam[string](document, "$db"); err != nil {
		return nil, lazyerrors.Error(err)
	}

	verbosity := "allPlansExecution"
	if value, _ := document.Get("verbosity"); value != nil && value != types.Null {
		var ok bool
		verbosity, ok = value.(string)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
				fmt.Sprintf("BSON field 'explain.verbosity' is the wrong type '%s', expected type 'string'", handlerparams.AliasFromType(value)),
				"verbosity")
		}

		switch verbosity {
		case "queryPlanner", "executionStats", "allPlansExecution":
		default:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
				fmt.Sprintf("Enumeration value '%s' for field 'explain.verbosity' is not a valid value.", verbosity), "verbosity")
		}
	}

	maxTimeMS, err := explainMaxTimeMS(document)
	if err != nil {
		return nil, err
	}

	var cmd *types.Document

	cmd, err = GetRequiredParam[*types.Document](document, document.Command())
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	// Only the outer read concern controls explain execution. MongoDB
	// checks the nested field's BSON type without parsing its options.
	if value, _ := cmd.Get("readConcern"); value != nil && (value != types.Null || cmd.Command() == "distinct") {
		if _, ok := value.(*types.Document); !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "readConcern must be an object")
		}
	}
	collectionless := false
	if cmd.Command() == "aggregate" {
		collection, collectionless, err = AggregateCollection(cmd)
	} else {
		collection, err = GetRequiredParam[string](cmd, cmd.Command())
	}
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	// Use the original command's parser for commands with a query argument.
	cmd = cmd.DeepCopy()
	cmd.Set("$db", db)
	params := &ExplainParams{DB: db, Collection: collection, Command: cmd, Verbosity: verbosity, MaxTimeMS: maxTimeMS, Collectionless: collectionless}
	switch cmd.Command() {
	case "count":
		count, err := GetCountParams(cmd, l)
		if err != nil {
			return nil, err
		}
		params.Count = count
		params.Filter, params.Skip, params.Limit = count.Filter, count.Skip, count.Limit
		return params, nil
	case "delete":
		deletion, err := GetDeleteParams(cmd, l)
		if err != nil {
			return nil, err
		}
		if len(deletion.Deletes) != 1 {
			message := "explained write batches must be of size 1"
			if len(deletion.Deletes) == 0 {
				message = "Write batch sizes must be between 1 and 100000. Got 0 operations."
			}
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidLength, message)
		}
		params.Delete = deletion
		return params, nil
	case "update":
		update, err := GetUpdateParams(cmd, l)
		if err != nil {
			return nil, err
		}
		if len(update.Updates) != 1 {
			message := "explained write batches must be of size 1"
			if len(update.Updates) == 0 {
				message = "Write batch sizes must be between 1 and 100000. Got 0 operations."
			}
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidLength, message)
		}
		params.Update = update
		return params, nil
	case "findAndModify", "findandmodify":
		fam, err := GetFindAndModifyParams(cmd, l)
		if err != nil {
			return nil, err
		}
		params.FindAndModify = fam
		return params, nil
	case "distinct":
		distinct, err := GetDistinctParams(cmd, l)
		if err != nil {
			return nil, err
		}
		params.Filter, params.DistinctKey = distinct.Filter, distinct.Key
		return params, nil
	}

	explain := cmd
	var filter, sort *types.Document

	filter, err = GetOptionalParam(explain, "filter", filter)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	sort, err = GetOptionalParam(explain, "sort", sort)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	var limit, skip int64

	if limit, err = GetLimitParam(explain); err != nil {
		return nil, err
	}

	if limit, err = handlerparams.GetValidatedNumberParamWithMinValue("explain", "limit", limit, 0); err != nil {
		return nil, err
	}

	if skip, err = getOptionalWholeNumberParam(explain, "skip"); err != nil {
		return nil, err
	}

	if skip, err = handlerparams.GetValidatedNumberParamWithMinValue("explain", "skip", skip, 0); err != nil {
		return nil, err
	}

	var stagesDocs []any

	if cmd.Command() == "aggregate" {
		var pipeline *types.Array

		pipeline, err = GetRequiredParam[*types.Array](explain, "pipeline")
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrMissingField,
				"BSON field 'aggregate.pipeline' is missing but a required field",
				document.Command(),
			)
		}

		stagesDocs = must.NotFail(iterator.ConsumeValues(pipeline.Iterator()))
		for _, d := range stagesDocs {
			if _, ok := d.(*types.Document); !ok {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrTypeMismatch,
					"Each element of the 'pipeline' array must be an object",
					document.Command(),
				)
			}
		}
	}

	params.Filter, params.Sort = filter, sort
	params.Skip, params.Limit = skip, limit
	params.StagesDocs, params.Aggregate = stagesDocs, cmd.Command() == "aggregate"
	return params, nil
}

// AggregateCollection parses the collection name or the collectionless aggregate sentinel.
func AggregateCollection(cmd *types.Document) (name string, collectionless bool, err error) {
	value, err := cmd.Get("aggregate")
	if err != nil {
		return "", false, err
	}
	if name, ok := value.(string); ok {
		return name, false, nil
	}
	number, err := handlerparams.GetWholeNumberParam(value)
	if err != nil || number != 1 {
		return "", false, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			"Invalid command format: the 'aggregate' field must specify a collection name or 1",
			"aggregate",
		)
	}
	return "", true, nil
}

// explainMaxTimeMS validates the outer deadline independently of the nested command.
func explainMaxTimeMS(document *types.Document) (int64, error) {
	value, err := document.Get("maxTimeMS")
	if err != nil {
		return 0, nil
	}

	whole, err := handlerparams.GetWholeNumberParam(value)
	switch {
	case errors.Is(err, handlerparams.ErrUnexpectedType):
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "maxTimeMS must be a number")
	case errors.Is(err, handlerparams.ErrNotWholeNumber):
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "maxTimeMS has non-integral value")
	case errors.Is(err, handlerparams.ErrInfinity), errors.Is(err, handlerparams.ErrLongExceededPositive):
		whole = math.MaxInt64
	case errors.Is(err, handlerparams.ErrLongExceededNegative):
		whole = math.MinInt64
	case err != nil:
		return 0, err
	}

	if whole < 0 || whole > math.MaxInt32 {
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
			fmt.Sprintf("%d value for maxTimeMS is out of range [0, %d]", whole, math.MaxInt32))
	}
	return whole, nil
}
