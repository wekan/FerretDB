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
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strings"
	"time"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/clientconn/cursor"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/stages"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/handler/session"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgAggregate implements `aggregate` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgAggregate(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	document, err := opMsgDocument(msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if !profileReadPipeline(connCtx, document) {
		if err := authorizeReadSources(connCtx, document); err != nil {
			return nil, err
		}
	}
	return h.runAggregate(connCtx, document, false, msg.Flags.FlagSet(wire.OpMsgMoreToCome))
}

// Only a direct aggregate can use the database admin grant. In particular,
// explain must not infer the authorized database from an embedded command.
// getMore rechecks the profile grant, so no branch may read another source.
func profileReadPipeline(ctx context.Context, command *types.Document) bool {
	target, _ := command.Get("aggregate")
	if target != profileCollection {
		return false
	}
	db, _ := command.Get("$db")
	name, _ := db.(string)
	if !common.HasDatabaseAdmin(ctx, name) {
		return false
	}
	raw, _ := command.Get("pipeline")
	pipeline, ok := raw.(*types.Array)
	return ok && diagnosticTransforms(pipeline, 0, true)
}

// runAggregate executes a pipeline for either a cursor reply or an explain summary.
func (h *Handler) runAggregate(connCtx context.Context, document *types.Document, explainExecution, noReply bool) (*wire.OpMsg, error) {
	start := time.Now()
	// Validate all pipelines, but only attach acknowledgment failures to writes.
	writeCtx := connCtx
	if !explainExecution {
		var err error
		writeCtx, err = h.prepareWriteConcern(connCtx, document)
		if err != nil {
			return nil, err
		}
	}

	cursorSession, err := h.sessions.OpenCursorSession(connCtx, document)
	if err != nil {
		return nil, err
	}
	defer watchOperationSession(connCtx, cursorSession.Context())()

	if err := common.Unimplemented(document, "explain"); err != nil {
		return nil, err
	}

	locale, err := parseCommandCollation(document)
	if err != nil {
		return nil, err
	}

	if err := checkValidationBypass(connCtx, document, "", ""); err != nil {
		return nil, err
	}
	common.Ignored(document, h.L, "readConcern", "comment")

	allowDiskUse, err := common.GetOptionalParam(document, "allowDiskUse", true)
	if err != nil {
		return nil, err
	}

	var dbName string

	if dbName, err = common.GetRequiredParam[string](document, "$db"); err != nil {
		return nil, err
	}

	cName, collectionless, err := common.AggregateCollection(document)
	if err != nil {
		return nil, err
	}
	collectionLevel := !collectionless
	if collectionless {
		cName = backends.DatabaseChangeJournalNamespace
	}
	var ok bool

	db, err := h.b.Database(dbName)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			msg := fmt.Sprintf("Invalid namespace specified '%s.%s'", dbName, cName)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, document.Command())
		}

		return nil, lazyerrors.Error(err)
	}

	var c backends.Collection
	if collectionLevel {
		c, err = db.Collection(cName)
		if err != nil {
			if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
				msg := fmt.Sprintf("Invalid collection name: %s", cName)
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, document.Command())
			}

			return nil, lazyerrors.Error(err)
		}

	}

	owner := cursorOwner(connCtx)

	v, _ := document.Get("maxTimeMS")
	if v == nil {
		v = int64(0)
	}

	// cannot use other existing handlerparams function, they return different error codes
	maxTimeMS, err := handlerparams.GetWholeNumberParam(v)
	if err != nil {
		switch {
		case errors.Is(err, handlerparams.ErrUnexpectedType):
			if _, ok = v.(types.NullType); ok {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrBadValue,
					"maxTimeMS must be a number",
					document.Command(),
				)
			}

			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				fmt.Sprintf(
					`BSON field 'aggregate.maxTimeMS' is the wrong type '%s', expected types '[long, int, decimal, double]'`,
					handlerparams.AliasFromType(v),
				),
				document.Command(),
			)
		case errors.Is(err, handlerparams.ErrNotWholeNumber):
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				"maxTimeMS has non-integral value",
				document.Command(),
			)
		case errors.Is(err, handlerparams.ErrLongExceededPositive):
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				fmt.Sprintf("%s value for maxTimeMS is out of range", types.FormatAnyValue(v)),
				document.Command(),
			)
		case errors.Is(err, handlerparams.ErrLongExceededNegative):
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrValueNegative,
				fmt.Sprintf("BSON field 'maxTimeMS' value must be >= 0, actual value '%s'", types.FormatAnyValue(v)),
				document.Command(),
			)
		default:
			return nil, lazyerrors.Error(err)
		}
	}

	if maxTimeMS < int64(0) {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrValueNegative,
			fmt.Sprintf("BSON field 'maxTimeMS' value must be >= 0, actual value '%s'", types.FormatAnyValue(v)),
			document.Command(),
		)
	}

	if maxTimeMS > math.MaxInt32 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			fmt.Sprintf("%v value for maxTimeMS is out of range", v),
			document.Command(),
		)
	}

	pipeline, err := common.GetRequiredParam[*types.Array](document, "pipeline")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			"'pipeline' option must be specified as an array",
			document.Command(),
		)
	}

	lifetime := session.TransactionLifetime(connCtx)
	if lifetime != nil {
		if err := validateTransactionPipeline(connCtx, db, pipeline); err != nil {
			return nil, err
		}
	}
	var sources []string
	var catalogAction string
	if common.HasLocalRoleRestrictions(connCtx) {
		catalogAction = pipelineCatalogAction(pipeline)
		sources = scopedPipelineSources(connCtx, pipeline)
	}
	aggregationStages := must.NotFail(iterator.ConsumeValues(pipeline.Iterator()))
	if locale != nil {
		connCtx, err = aggregateReadCollation(connCtx, document, aggregationStages, locale)
		if err != nil {
			return nil, err
		}
	}
	if referencesSystemVariables(pipeline) {
		if err := h.bindPipelineSystemVariables(connCtx, aggregationStages); err != nil {
			return nil, err
		}
	}
	vars, err := aggregateCommandBindings(connCtx, document)
	if err != nil {
		return nil, err
	}
	// Validate lexical scopes before folding can remove an unreachable branch.
	scope := aggregateVariableScope(vars)
	var listingData any
	var watching, diagnosticSource, persistentSessions bool
	if len(aggregationStages) != 0 {
		first, _ := aggregationStages[0].(*types.Document)
		watching = first != nil && first.Has("$changeStream")
		persistentSessions = first != nil && first.Has("$listSessions")
		diagnosticSource = persistentSessions || first != nil && (first.Has("$listLocalSessions") || first.Has("$currentOp"))
	}
	var readLevel string
	rawConcern, _ := document.Get("readConcern")
	if rc, ok := rawConcern.(*types.Document); ok && !explainExecution {
		if _, dup := rc.FindDuplicateKey(); dup {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(40413), "Duplicate readConcern field")
		}
		value, _ := rc.Get("level")
		readLevel, _ = value.(string)
		if watching && readLevel != "" && readLevel != "majority" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "$changeStream requires majority read concern")
		}
	}
	for i, entry := range aggregationStages {
		if stage, ok := entry.(*types.Document); ok {
			if err := validateChangeStreamStage(stage, i, len(aggregationStages), watching); err != nil {
				return nil, err
			}
			if err := stages.ValidateTextMatchPosition(stage, i == 0); err != nil {
				return nil, err
			}
			if err := stages.ValidateStageVariables(connCtx, stage, scope); err != nil {
				return nil, err
			}
		}
	}
	if err := optimizeAggregateConstants(connCtx, aggregationStages, vars); err != nil {
		return nil, err
	}

	documentsExpr, err := stages.CollectionlessSource(aggregationStages, !collectionLevel && !watching && !diagnosticSource)
	if err != nil {
		return nil, err
	}
	if err := stages.ResolveGeoNearConstants(connCtx, aggregationStages, vars); err != nil {
		return nil, err
	}

	if len(aggregationStages) != 0 {
		if first, ok := aggregationStages[0].(*types.Document); ok && first.Has("$changeStream") {
			if explainExecution {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "Execution statistics are unavailable for change streams")
			}
			opts, err := parseChangeStream(connCtx, aggregationStages)
			if err != nil {
				return nil, err
			}
			batchSize, err := aggregateBatchSize(document)
			if err != nil {
				return nil, err
			}
			if err := validateChangeStreamNamespace(dbName, cName, collectionLevel, opts.allChangesForCluster); err != nil {
				return nil, err
			}
			// An unacknowledged client cannot receive a stream cursor ID.
			if noReply {
				return sessionOKResponse()
			}
			readCtx := connCtx
			if maxTimeMS > 0 {
				var cancel context.CancelFunc
				readCtx, cancel = context.WithTimeout(connCtx, time.Duration(maxTimeMS)*time.Millisecond)
				defer cancel()
			}
			result, err := h.openChangeStream(connCtx, readCtx, dbName, cName, owner, db, c, opts, batchSize, cursorSession)
			return result, handleMaxTimeMSError(err, maxTimeMS, "aggregate")
		}
	}

	var supplied []*types.Document
	var documentsPlan *types.Array
	var stageStats []aggregations.StageExecutionStats
	if explainExecution {
		stageStats = make([]aggregations.StageExecutionStats, len(aggregationStages))
	}
	if documentsExpr != nil {
		sourceStart := time.Now()
		supplied, err = stages.EvaluateDocuments(connCtx, documentsExpr, vars)
		if len(stageStats) != 0 {
			stageStats[0].Elapsed = time.Since(sourceStart)
		}
		if err != nil {
			return nil, err
		}
		if explainExecution {
			expr, err := documentsExplainExpression(connCtx, documentsExpr, vars)
			if err != nil {
				return nil, err
			}
			documentsPlan = documentsExplainSource(expr)
		}
		aggregationStages = aggregationStages[1:]
	}

	stagesDocuments := make([]aggregations.Stage, 0, len(aggregationStages))
	collStatsDocuments := make([]aggregations.Stage, 0, len(aggregationStages))

	var output *aggregateOutput
	var merge *aggregateMerge
	var listSpec *types.Document
	var indexStats bool

	for i, v := range aggregationStages {
		if documentsExpr != nil {
			i++ // $documents was consumed as the initial source.
		}
		var d *types.Document

		if d, ok = v.(*types.Document); !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				"Each element of the 'pipeline' array must be an object",
				document.Command(),
			)
		}

		if d.Len() == 1 && d.Has("$currentOp") {
			if i != 0 {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(40602),
					"$currentOp is only valid as the first stage in a pipeline")
			}
			if collectionLevel || dbName != "admin" {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace,
					"$currentOp must be run against the 'admin' database with {aggregate: 1}")
			}
			sourceStart := time.Now()
			spec := must.NotFail(d.Get("$currentOp"))
			if opts, ok := spec.(*types.Document); ok {
				all, _ := opts.Get("allUsers")
				listingData = &diagnosticCursor{stage: "$currentOp", allUsers: all == true}
			}
			supplied, err = h.currentOpDocuments(connCtx, spec)
			if len(stageStats) > 0 {
				stageStats[0].Elapsed += time.Since(sourceStart)
			}
			if err != nil {
				return nil, err
			}
			continue
		}

		if d.Len() == 1 && d.Has("$listLocalSessions") {
			if i != 0 {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(40602),
					"$listLocalSessions is only valid as the first stage in a pipeline")
			}
			if collectionLevel {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace,
					"$listLocalSessions must be run against the database with {aggregate: 1}, not a collection")
			}
			if document.Has("autocommit") {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(263),
					"$listLocalSessions cannot be used in a transaction")
			}
			spec := must.NotFail(d.Get("$listLocalSessions"))
			sourceStart := time.Now()
			listingData = &diagnosticCursor{stage: "$listLocalSessions", spec: spec}
			supplied, err = h.listLocalSessionDocuments(connCtx, spec)
			if len(stageStats) > 0 {
				stageStats[0].Elapsed += time.Since(sourceStart)
			}
			if err != nil {
				return nil, err
			}
			continue
		}

		if d.Len() == 1 && d.Has("$listSessions") {
			if i != 0 {
				return nil, handlererrors.NewCommandErrorMsg(40602, "$listSessions is only valid as the first stage in a pipeline")
			}
			if !collectionLevel || dbName != "config" || cName != "system.sessions" {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, "$listSessions may only be run against config.system.sessions")
			}
			if document.Has("autocommit") {
				return nil, handlererrors.NewCommandErrorMsg(263, "$listSessions cannot be used in a transaction")
			}
			sourceStart := time.Now()
			spec := must.NotFail(d.Get("$listSessions"))
			listingData = &diagnosticCursor{stage: "$listSessions", spec: spec}
			supplied, err = h.listSessionDocuments(connCtx, spec)
			if len(stageStats) > 0 {
				stageStats[0].Elapsed += time.Since(sourceStart)
			}
			if err != nil {
				return nil, err
			}
			continue
		}

		if d.Len() == 1 && d.Has("$indexStats") {
			if i != 0 {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(40602),
					"$indexStats is only valid as the first stage in a pipeline")
			}
			if document.Has("autocommit") {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(263), "$indexStats cannot be used in a transaction")
			}
			spec, _ := d.Get("$indexStats")
			if fields, ok := spec.(*types.Document); !ok || fields.Len() != 0 {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(28803),
					"The $indexStats stage specification must be an empty object")
			}
			indexStats = true
			continue
		}

		if err := stages.ValidateGeoNearPosition(d, i == 0); err != nil {
			return nil, err
		}

		if (d.Has("$rankFusion") || d.Has("$scoreFusion")) && (i != 0 || !collectionLevel) {
			return nil, handlererrors.NewCommandErrorMsg(10170100,
				"$rankFusion/$scoreFusion can only be the first stage of an aggregation pipeline.")
		}

		if d.Has("$vectorSearch") && i != 0 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue, "$vectorSearch must be the first stage", "aggregate",
			)
		}

		if d.Has("$listSearchIndexes") {
			if i != 0 || d.Len() != 1 {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$listSearchIndexes must be the first stage")
			}
			listSpec, err = common.GetRequiredParam[*types.Document](d, "$listSearchIndexes")
			if err != nil {
				return nil, err
			}
			continue
		}

		writeStage, err := aggregationWriteStage(d, i == pipeline.Len()-1)
		if err != nil {
			return nil, err
		}
		if writeStage != "" {
			if readLevel == "linearizable" {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, writeStage+" does not support linearizable read concern")
			}
			collation, err := parseCommandCollation(document)
			if err != nil {
				return nil, err
			}
			if err := h.validateAggregationWriteTarget(connCtx, writeStage, must.NotFail(d.Get(writeStage)), document, collation); err != nil {
				return nil, err
			}
			if writeStage == "$out" && !explainExecution {
				output, err = h.prepareAggregateOutput(connCtx, dbName, must.NotFail(d.Get(writeStage)))
				if err != nil {
					return nil, err
				}
				continue
			}
			if writeStage == "$merge" && !explainExecution {
				merge, err = h.prepareAggregateMerge(connCtx, dbName, must.NotFail(d.Get(writeStage)), vars, collation)
				if err != nil {
					return nil, err
				}
				continue
			}
		}

		var s aggregations.Stage

		if s, err = stages.NewStageContext(connCtx, d); err != nil {
			return nil, err
		}

		switch d.Command() {
		case "$collStats":
			if i > 0 {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrCollStatsIsNotFirstStage,
					"$collStats is only valid as the first stage in a pipeline",
					document.Command(),
				)
			}

			collStatsDocuments = append(collStatsDocuments, s)
		default:
			stagesDocuments = append(stagesDocuments, s)
			collStatsDocuments = append(collStatsDocuments, s) // It's possible to apply any stage after $collStats stage
		}
	}

	// Validate the cursor after the pipeline.
	batchSize, err := aggregateBatchSize(document)
	if err != nil {
		return nil, err
	}

	geoNear := len(aggregationStages) != 0 && aggregationStages[0].(*types.Document).Has("$geoNear")
	if geoNear {
		value, _ := document.Get("hint")
		hint, err := readGeoNearHint(value)
		if err != nil {
			return nil, err
		}
		stages.SetGeoNearHint(collStatsDocuments[0], hint)
	}

	closer := iterator.NewMultiCloser()
	executionCtx, cancelCursor, stopRequest := transactionCursorExecution(connCtx, closer)
	defer stopRequest()
	ctx, budget := cursor.NewTimeBudget(executionCtx, cursorExecutionLimit(connCtx, maxTimeMS))
	defer budget.Start()()
	if budget != nil {
		closer.Add(budget)
	}

	var iter iterator.Interface[struct{}, *types.Document]

	if err = stages.BindGeoNearIndexes(ctx, collStatsDocuments, cName, vars, aggregateIndexLister(db)); err != nil {
		closer.Close()
		return nil, handleMaxTimeMSError(err, maxTimeMS, "aggregate")
	}

	var initial types.DocumentsIterator
	if indexStats {
		sourceStart := time.Now()
		records, err := h.indexStatsDocuments(ctx, c)
		if len(stageStats) > 0 {
			stageStats[0].Elapsed += time.Since(sourceStart)
		}
		if err != nil {
			closer.Close()
			return nil, handleMaxTimeMSError(err, maxTimeMS, "aggregate")
		}
		initial = iterator.Values(iterator.ForSlice(records))
		closer.Add(initial)
	}

	if listSpec != nil {
		sourceStart := time.Now()
		records, err := listSearchIndexes(ctx, db, cName, listSpec)
		if len(stageStats) > 0 {
			stageStats[0].Elapsed += time.Since(sourceStart)
		}
		if err != nil {
			closer.Close()
			return nil, handleMaxTimeMSError(err, maxTimeMS, "aggregate")
		}
		initial = iterator.Values(iterator.ForSlice(records))
		closer.Add(initial)
	}
	// Count documents as they enter the pipeline, including foreign reads.
	// Blocking stages may consume input before the first cursor batch.
	var execution *cursor.AggregateStats
	var keys *cursor.KeyCount
	var candidates, examined *int64
	reads := measureProfileRead(connCtx)
	if reads != nil {
		execution = new(cursor.AggregateStats)
		keys = &connCtx.Value(profileReadKey{}).(*profileRead).batchKeys
		candidates = new(int64)
		examined = &reads.candidates
	}
	if err := stages.BindSearchIndexes(stagesDocuments, cName, func(name string, search *stages.VectorSearch) error {
		return bindVectorSearch(ctx, db, name, search, candidates)
	}, func(name, index string) (*types.Document, error) { return textIndexDefinition(ctx, db, name, index) }); err != nil {
		closer.Close()
		return nil, handleMaxTimeMSError(err, maxTimeMS, "aggregate")
	}

	stages.BindAggregationSources(collStatsDocuments, allowDiskUse, aggregateSource(db, candidates, execution))

	// Load the foreign input of lookup and union stages before execution.
	var bindingStats []aggregations.StageExecutionStats
	if stageStats != nil {
		bindingStats = stageStats[len(stageStats)-len(collStatsDocuments):]
	}
	lookupPushdown := func(field string) bool {
		return !h.DisablePushdown && !common.HasReadCollation(ctx) && (h.NestedPushdownSuperset || h.NestedLookupPushdown || !strings.ContainsRune(field, '.'))
	}
	if err = stages.BindForeignDocuments(ctx, collStatsDocuments, bindingStats, lookupPushdown, func(ctx context.Context, name string, search *stages.VectorSearch, params *backends.QueryParams) (*backends.QueryResult, error) {
		if search.HasNativeCandidates() {
			return &backends.QueryResult{Iter: iterator.Values(iterator.ForSlice([]*types.Document(nil)))}, nil
		}
		if params == nil {
			params = new(backends.QueryParams)
		}
		params.Operation = "aggregate"
		if h.DisablePushdown || common.HasReadCollation(ctx) {
			params.Filter = nil
		} else if search != nil && h.VectorPrefilterPushdown {
			params.VectorPrefilter = true
			params.Filter = search.CandidateFilter(h.VectorPrefilterNumeric, h.VectorPrefilterAllNumeric, h.VectorPrefilterDates)
		}
		coll, err := db.Collection(name)
		if err != nil {
			return nil, err
		}
		if execution != nil && params.PlanStats == nil {
			params.PlanStats = new(backends.QueryPlanStats)
		}
		result, err := coll.Query(ctx, params)
		if err == nil {
			result.Iter = profileInput(ctx, result.Iter, candidates, execution, params)
		}
		return result, err
	}); err != nil {
		closer.Close()
		return nil, handleMaxTimeMSError(err, maxTimeMS, "aggregate")
	}

	if !collectionLevel || persistentSessions {
		initial = iterator.Values(iterator.ForSlice(supplied))
		iter, err = processStagesDocuments(ctx, closer, &stagesDocumentsParams{
			stages: stagesDocuments, initial: initial, stats: stageStats,
		})
	} else if indexStats {
		iter, err = processStagesDocuments(ctx, closer, &stagesDocumentsParams{
			stages: stagesDocuments, initial: initial, stats: stageStats,
		})
	} else if len(collStatsDocuments) == len(stagesDocuments) {
		filter, sort := aggregations.GetPushdownQuery(aggregationStages)
		sort = common.AggregationPushdownSort(sort, filter)

		// only documents stages or no stages - fetch documents from the DB and apply stages to them
		value, _ := document.Get("hint")
		if err := validateTextIndexHint(filter, value); err != nil {
			closer.Close()
			return nil, err
		}
		var hint any
		if !geoNear {
			if hint, err = readIndexHint(value); err != nil {
				closer.Close()
				return nil, err
			}
		}
		qp := &backends.QueryParams{Operation: "aggregate", IndexHint: hint}
		if reads != nil {
			qp.PlanStats = &reads.plan
		}

		// A counting pipeline ($match ... then $count, or $group {_id: const,
		// n: {$sum: 1}}) reads only its $match filters; decode just those.
		qp.DecodeFields = countPipelineDecodeFields(aggregationStages)

		search := stages.FirstVectorSearch(stagesDocuments)
		switch {
		case h.DisablePushdown || common.HasReadCollation(ctx):
		case search != nil && h.VectorPrefilterPushdown:
			qp.VectorPrefilter = true
			qp.Filter = search.CandidateFilter(h.VectorPrefilterNumeric, h.VectorPrefilterAllNumeric, h.VectorPrefilterDates)
		case h.EnableNestedPushdown || h.NestedPushdownSuperset || filter == nil:
			qp.Filter = filter
		default:
			qp.Filter = filter.DeepCopy()
			for _, k := range qp.Filter.Keys() {
				if strings.ContainsRune(k, '.') {
					qp.Filter.Remove(k)
				}
			}
		}

		if sort, err = common.ValidateAggregationSourceSort(sort); err != nil {
			closer.Close()

			var pathErr *types.PathError
			if errors.As(err, &pathErr) && pathErr.Code() == types.ErrPathElementEmpty {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrPathContainsEmptyElement,
					"FieldPath field names may not be empty strings.",
					document.Command(),
				)
			}

			return nil, err
		}

		var cList *backends.ListCollectionsResult

		collectionParam := backends.ListCollectionsParams{Name: cName}
		if cList, err = db.ListCollections(ctx, &collectionParam); err != nil {
			closer.Close()
			return nil, handleMaxTimeMSError(err, maxTimeMS, "aggregate")
		}

		var cInfo backends.CollectionInfo

		if len(cList.Collections) > 0 {
			cInfo = cList.Collections[0]
		} else {
			ctx = stages.WithMissingBucketSource(ctx)
		}

		switch {
		case h.DisablePushdown:
			// Pushdown disabled
		case sort.Len() == 0 && cInfo.Capped():
			// Pushdown default recordID sorting for capped collections
			qp.Sort = must.NotFail(types.NewDocument("$natural", int64(1)))
		case sort.Len() == 1:
			if sort.Keys()[0] != "$natural" {
				break
			}

			if !cInfo.Capped() {
				closer.Close()
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrNotImplemented,
					"$natural sort for non-capped collection is not supported.",
					"aggregate",
				)
			}

			qp.Sort = sort
		}

		iter, err = processStagesDocuments(ctx, closer, &stagesDocumentsParams{
			c: c, qp: qp, stages: stagesDocuments, initial: initial, stats: stageStats,
			execution:  execution,
			candidates: candidates,
			countAll:   hint == nil && !h.DisablePushdown && countPipelineMatchesAll(aggregationStages),
		})
	} else {
		// TODO https://github.com/FerretDB/FerretDB/issues/2423
		statistics := stages.GetStatistics(collStatsDocuments)

		iter, err = processStagesStats(ctx, closer, &stagesStatsParams{
			c, db, dbName, cName, statistics, collStatsDocuments, stageStats,
		})
	}

	if err != nil {
		closer.Close()
		return nil, handleMaxTimeMSError(err, maxTimeMS, "aggregate")
	}

	closer.Add(iter)

	if explainExecution {
		defer closer.Close()
		returned, err := countExplainResults(iter)
		if err != nil {
			return nil, handleMaxTimeMSError(err, maxTimeMS, "aggregate")
		}
		summary := explainExecutionSummary(returned, start)
		if len(stageStats) != 0 {
			report, err := aggregateStageReport(ctx, pipeline, stageStats, vars)
			if err != nil {
				return nil, handleMaxTimeMSError(err, maxTimeMS, "aggregate")
			}
			if documentsPlan != nil {
				report, err = expandDocumentsExplain(ctx, report, documentsPlan, &stageStats[0], 1)
				if err != nil {
					return nil, handleMaxTimeMSError(err, maxTimeMS, "aggregate")
				}
			}
			summary.Set("stages", report)
		}
		return documentOpMsg(summary)
	}

	if output != nil || merge != nil {
		defer closer.Close()
		var err error
		if output != nil {
			err = h.writeAggregateOutput(common.WithValidationBypass(ctx, document), output, iter)
		} else {
			err = h.writeAggregateMerge(common.WithValidationBypass(ctx, document), merge, iter, allowDiskUse)
		}
		if err != nil {
			err = handleMaxTimeMSError(err, maxTimeMS, "aggregate")
			ack, _ := writeCtx.Value(writeConcernKey{}).(writeAcknowledgment)
			var commandErr *handlererrors.CommandError
			if ack.failure != nil && errors.As(err, &commandErr) {
				return nil, commandErr.WithWriteConcernError(must.NotFail(bson.FromDocument(ack.failure)))
			}
			return nil, err
		}
		if examined != nil {
			*examined = *candidates
			execution.Examined = *examined
			*keys = execution.KeyTotal()
			finishAggregateProfile(connCtx, execution)
		}
		return h.operationReply(writeCtx, document, must.NotFail(types.NewDocument(
			"cursor", must.NotFail(types.NewDocument(
				"firstBatch", types.MakeArray(0),
				"id", int64(0),
				"ns", dbName+"."+cName,
			)),
			"ok", float64(1),
		)))
	}

	// MongoDB allows an additional 16 KiB for internally generated BSON.
	maxResultSize := int64(h.MaxBsonObjectSizeBytes) + 16*1024
	results := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		key, doc, err := iter.Next()
		if err != nil {
			return key, nil, err
		}
		if size := bson.DocumentSize(doc); size > maxResultSize {
			return key, nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBSONObjectTooLarge,
				fmt.Sprintf("Aggregate result size %d exceeds maximum %d", size, maxResultSize))
		}
		return key, doc, nil
	})
	closer.Add(results)

	if lifetime == nil {
		cancelCursor = retainOperation(ctx)
	}
	var summary string
	if reads != nil {
		summary = reads.plan.Summary
	}
	cursor := h.cursors.NewCursor(ctx, iterator.WithClose(results, closer.Close), &cursor.NewParams{
		Data:          listingData,
		Owner:         owner,
		Origin:        "aggregate",
		ReadSources:   sources,
		CatalogAction: catalogAction,
		Aggregate:     execution,
		Candidates:    candidates,
		PlanSummary:   summary,
		Budget:        budget,
		Cancel:        cancelCursor,
		DB:            dbName,
		Collection:    cName,

		Type:        cursor.Normal,
		Session:     cursorSession,
		Transaction: lifetime,
	})

	cursorID := cursor.ID

	docs, exhausted, err := cursor.ReadBatchMeasured(batchSize, examined, keys)
	if budget.Expired() {
		err = context.DeadlineExceeded
	}
	if err != nil {
		cursor.Close()
		return nil, handleMaxTimeMSError(err, maxTimeMS, "aggregate")
	}

	h.L.DebugContext(
		ctx,
		"Got first batch",
		slog.Int64("cursor_id", cursorID),
		slog.String("type", cursor.Type.String()),
		slog.Int("count", len(docs)),
		slog.Int64("batch_size", batchSize),
	)

	cursor.RecordBatch(len(docs))

	firstBatch := types.MakeArray(len(docs))
	for _, doc := range docs {
		firstBatch.Append(doc)
	}

	if noReply {
		cursor.Close()
		return sessionOKResponse()
	}
	if exhausted {
		finishAggregateProfile(connCtx, execution)
		// let the client know that there are no more results
		cursorID = 0

		cursor.Close()
	}

	return h.operationReply(connCtx, document,
		must.NotFail(types.NewDocument(
			"cursor", must.NotFail(types.NewDocument(
				"firstBatch", firstBatch,
				"id", cursorID,
				"ns", dbName+"."+cName,
			)),
			"ok", float64(1),
		)),
	)
}

// processMeasuredAggregatePipeline measures compiled stages after source selection
// and binding, so backend vector search and stage-specific binding still see
// the original stage types.
func processMeasuredAggregatePipeline(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, pipeline []aggregations.Stage, stats []aggregations.StageExecutionStats) (types.DocumentsIterator, error) {
	if len(stats) == len(pipeline)+1 {
		// A source stage such as $documents or $indexStats supplied the input.
		iter = stats[0].MeasureOutput(iter)
		stats = stats[1:]
	}
	return aggregations.ProcessPipelineWithStats(ctx, iter, closer, pipeline, stats)
}

// aggregateStageReport combines submitted stage specifications with measurements.
func aggregateStageReport(ctx context.Context, pipeline *types.Array, stats []aggregations.StageExecutionStats, vars *types.Document) (*types.Array, error) {
	report := types.MakeArray(len(stats))
	for i, stat := range stats {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		spec := must.NotFail(pipeline.Get(i)).(*types.Document).DeepCopy()
		if stat.NamedBranches != nil {
			branches := must.NotFail(spec.Get(spec.Command())).(*types.Document)
			if spec.Has("$rankFusion") || spec.Has("$scoreFusion") {
				input := must.NotFail(branches.Get("input")).(*types.Document)
				branches = must.NotFail(input.Get("pipelines")).(*types.Document)
			}
			for _, name := range branches.Keys() {
				branch := must.NotFail(branches.Get(name)).(*types.Array)
				child, err := aggregateStageReport(ctx, branch, stat.NamedBranches[name], vars)
				if err != nil {
					return nil, err
				}
				branches.Set(name, child)
			}
		}
		if stat.Pipeline != nil && (!spec.Has("$unionWith") || stat.UnionInvocations != 0) {
			nested := must.NotFail(spec.Get(spec.Keys()[0])).(*types.Document)
			branch := must.NotFail(nested.Get("pipeline")).(*types.Array)
			branchVars := vars
			if spec.Has("$lookup") {
				// Correlated bindings can differ across invocations of this pipeline.
				branchVars = nil
			}
			measured, err := aggregateStageReport(ctx, branch, stat.Pipeline, branchVars)
			if err != nil {
				return nil, err
			}
			if spec.Has("$unionWith") {
				source, err := inlineUnionSource(ctx, branch, branchVars)
				if err != nil {
					return nil, err
				}
				if source != nil {
					measured, err = expandDocumentsExplain(ctx, measured, source, &stat.Pipeline[0], stat.UnionInvocations)
					if err != nil {
						return nil, err
					}
				}
			}
			nested.Set("pipeline", measured)
		}
		if source := stat.LookupSource; source != nil {
			if source.Filtered {
				spec.Set("nCandidatesRead", source.DocsExamined)
				if source.IndexesUsed != nil {
					indexes := types.MakeArray(len(source.IndexesUsed))
					for _, name := range source.IndexesUsed {
						indexes.Append(name)
					}
					spec.Set("indexesUsed", indexes)
				}
			} else {
				spec.Set("totalDocsExamined", source.DocsExamined)
				spec.Set("collectionScans", source.CollectionScans)
				spec.Set("totalKeysExamined", int64(0))
				spec.Set("indexesUsed", types.MakeArray(0))
			}
		}
		if spec.Has("$vectorSearch") {
			spec.Set("nCandidatesRead", stat.VectorCandidatesRead)
		}
		spec.Set("nReturned", stat.Returned)
		if stat.Spills > 0 {
			spec.Set("usedDisk", true)
			spec.Set("spills", stat.Spills)
		}
		spec.Set("executionTimeMillisEstimate", stat.Elapsed.Milliseconds())
		report.Append(spec)
	}
	return report, ctx.Err()
}

func aggregateBatchSize(document *types.Document) (int64, error) {
	v, _ := document.Get("cursor")
	if v == nil {
		return 0, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			"The 'cursor' option is required, except for aggregate with the explain argument",
			document.Command(),
		)
	}

	cursorDoc, ok := v.(*types.Document)
	if !ok {
		return 0, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			fmt.Sprintf(
				`BSON field 'cursor' is the wrong type '%s', expected type 'object'`,
				handlerparams.AliasFromType(v),
			),
			document.Command(),
		)
	}

	v, _ = cursorDoc.Get("batchSize")
	if v == nil {
		v = int32(101)
	}

	return handlerparams.GetValidatedNumberParamWithMinValue(document.Command(), "batchSize", v, 0)
}

// stagesDocumentsParams contains the parameters for processStagesDocuments.
type stagesDocumentsParams struct {
	c          backends.Collection
	qp         *backends.QueryParams
	stages     []aggregations.Stage
	execution  *cursor.AggregateStats
	candidates *int64

	// countAll: the pipeline only counts the whole collection (count_all.go).
	countAll bool
	initial  types.DocumentsIterator
	stats    []aggregations.StageExecutionStats
}

// processStagesDocuments retrieves the documents from the database and then processes them through the stages.
func processStagesDocuments(ctx context.Context, closer *iterator.MultiCloser, p *stagesDocumentsParams) (types.DocumentsIterator, error) { //nolint:lll // for readability
	if err := stages.BindTextMatch(ctx, p.c, p.stages); err != nil {
		closer.Close()
		return nil, err
	}
	var iter types.DocumentsIterator

	if stages.FirstVectorSearch(p.stages).HasNativeCandidates() {
		iter = iterator.Values(iterator.ForSlice([]*types.Document(nil)))
	} else if p.initial != nil {
		iter = p.initial
	} else if p.countAll {
		// countDocuments({}): counted by the database (count_all.go).
		counted, err := countedDocuments(ctx, p.c)
		if err != nil {
			closer.Close()
			return nil, err
		}

		iter = counted
	} else {
		queryRes, err := p.c.Query(ctx, p.qp)
		if err != nil {
			closer.Close()
			return nil, lazyerrors.Error(indexHintError(err))
		}

		iter = profileInput(ctx, queryRes.Iter, p.candidates, p.execution, p.qp)
	}

	closer.Add(iter)

	return processMeasuredAggregatePipeline(ctx, iter, closer, p.stages, p.stats)
}

// stagesStatsParams contains the parameters for processStagesStats.
type stagesStatsParams struct {
	c          backends.Collection
	db         backends.Database
	dbName     string
	cName      string
	statistics map[stages.Statistic]struct{}
	stages     []aggregations.Stage
	stats      []aggregations.StageExecutionStats
}

// processStagesStats retrieves the statistics from the database and then processes them through the stages.
//
// Move $collStats specific logic to its stage.
// TODO https://github.com/FerretDB/FerretDB/issues/2423
func processStagesStats(ctx context.Context, closer *iterator.MultiCloser, p *stagesStatsParams) (types.DocumentsIterator, error) { //nolint:lll // for readability
	sourceStart := time.Now()
	// Clarify what needs to be retrieved from the database and retrieve it.
	_, hasCount := p.statistics[stages.StatisticCount]
	_, hasStorage := p.statistics[stages.StatisticStorage]

	var host string
	var err error

	host, err = os.Hostname()
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	doc := must.NotFail(types.NewDocument(
		"ns", p.dbName+"."+p.cName,
		"host", host,
		"localTime", time.Now().UTC().Format(time.RFC3339),
	))

	var (
		collStats *backends.CollectionStatsResult
		cInfo     backends.CollectionInfo
		nIndexes  int64
	)

	if hasCount || hasStorage {
		collStats, err = p.c.Stats(ctx, new(backends.CollectionStatsParams))
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrNamespaceNotFound,
				fmt.Sprintf("ns not found: %s.%s", p.dbName, p.cName),
				"aggregate",
			)
		}

		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		var cList *backends.ListCollectionsResult
		collectionParam := backends.ListCollectionsParams{Name: p.cName}

		if cList, err = p.db.ListCollections(ctx, &collectionParam); err != nil {
			return nil, lazyerrors.Error(err)
		}

		if len(cList.Collections) > 0 {
			cInfo = cList.Collections[0]
		}

		var iList *backends.ListIndexesResult

		iList, err = p.c.ListIndexes(ctx, new(backends.ListIndexesParams))
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) {
			iList = new(backends.ListIndexesResult)
			err = nil
		}

		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		nIndexes = int64(len(iList.Indexes))
	}

	if hasStorage {
		pairs := []any{"size", collStats.SizeTotal}
		if collStats.TimeSeries != nil {
			pairs = append(pairs, "timeseries", timeSeriesStatsDocument(p.dbName, p.cName, collStats.TimeSeries))
		} else {
			var avgObjSize int64
			if collStats.CountDocuments > 0 {
				avgObjSize = collStats.SizeCollection / collStats.CountDocuments
			}
			pairs = append(pairs, "count", collStats.CountDocuments, "avgObjSize", avgObjSize)
		}

		indexSizes := types.MakeDocument(len(collStats.IndexSizes))
		for _, indexSize := range collStats.IndexSizes {
			indexSizes.Set(indexSize.Name, indexSize.Size)
		}

		pairs = append(pairs,
			"storageSize", collStats.SizeCollection,
			"freeStorageSize", collStats.SizeFreeStorage,
			"capped", cInfo.Capped(),
			"nindexes", nIndexes,
			// TODO https://github.com/FerretDB/FerretDB/issues/2447
			"indexDetails", must.NotFail(types.NewDocument()),
			// TODO https://github.com/FerretDB/FerretDB/issues/2447
			"indexBuilds", must.NotFail(types.NewDocument()),
			"totalIndexSize", collStats.SizeIndexes,
			"totalSize", collStats.SizeTotal,
			"indexSizes", indexSizes,
		)
		doc.Set("storageStats", must.NotFail(types.NewDocument(pairs...)))
	}

	if hasCount {
		count := collStats.CountDocuments
		if collStats.TimeSeries != nil {
			count = collStats.TimeSeries.Count
		}
		doc.Set("count", count)
	}

	if len(p.stats) > 0 {
		p.stats[0].Elapsed += time.Since(sourceStart)
	}

	// Process the retrieved statistics through the stages.
	iter := iterator.Values(iterator.ForSlice([]*types.Document{doc}))
	closer.Add(iter)

	return processMeasuredAggregatePipeline(ctx, iter, closer, p.stages, p.stats)
}

// readGeoNearHint keeps a valid $natural hint so geospatial index selection
// can reject it rather than silently planning without a hint.
func readGeoNearHint(value any) (any, error) {
	hint, err := readIndexHint(value)
	if err != nil {
		return nil, err
	}
	if spec, ok := value.(*types.Document); ok && spec.Has("$natural") {
		return spec, nil
	}
	return hint, nil
}

// aggregateSource opens a collection for pipeline reads and multikey checks.
func aggregateSource(db backends.Database, candidates *int64, execution *cursor.AggregateStats) func(context.Context, string) (types.DocumentsIterator, error) {
	return func(ctx context.Context, name string) (types.DocumentsIterator, error) {
		foreign, err := db.Collection(name)
		if err != nil {
			return nil, err
		}
		qp := &backends.QueryParams{Operation: "aggregate"}
		if execution != nil {
			qp.PlanStats = new(backends.QueryPlanStats)
		}
		res, err := foreign.Query(ctx, qp)
		if err != nil {
			return nil, err
		}
		return profileInput(ctx, res.Iter, candidates, execution, qp), nil
	}
}

// aggregateIndexLister reads metadata for geospatial index selection.
func aggregateIndexLister(db backends.Database) func(context.Context, string) (*backends.ListIndexesResult, error) {
	return func(ctx context.Context, name string) (*backends.ListIndexesResult, error) {
		target, err := db.Collection(name)
		if err != nil {
			return nil, err
		}
		indexes, err := target.ListIndexes(ctx, &backends.ListIndexesParams{GeoHistory: true})
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist, backends.ErrorCodeDatabaseDoesNotExist) {
			return &backends.ListIndexesResult{TextIndexMetadata: true}, nil
		}
		if err != nil {
			return nil, err
		}
		return indexes, nil
	}
}

// optimizeAggregateConstants binds command variables and folds deterministic expressions.
func optimizeAggregateConstants(ctx context.Context, pipeline []any, vars *types.Document) error {
	if err := stages.BindPipelineConstants(ctx, pipeline, vars); err != nil {
		return err
	}
	return stages.FoldPipelineConstants(ctx, pipeline)
}

// aggregateVariableScope contains system and command variables visible before
// entering a stage or a nested lexical scope.
func aggregateVariableScope(vars *types.Document) map[string]bool {
	scope := map[string]bool{"NOW": true, "CLUSTER_TIME": true, "SEARCH_META": false, "USER_ROLES": true}
	for _, name := range vars.Keys() {
		scope[name] = true
	}
	return scope
}

// aggregateCommandBindings validates and evaluates the aggregate command's let constants.
func aggregateCommandBindings(ctx context.Context, command *types.Document) (*types.Document, error) {
	bindings, err := common.GetOptionalParam(command, "let", (*types.Document)(nil))
	if err != nil {
		return nil, err
	}
	return operators.ConstantBindingsContext(ctx, bindings)
}

// aggregateReadCollation permits stages whose comparison semantics are
// covered by the read collator.
func aggregateReadCollation(ctx context.Context, cmd *types.Document, pipeline []any, spec *types.Document) (context.Context, error) {
	unsupported := handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented, "Unsupported aggregation for locale comparison", "collation")
	if bindings, err := cmd.Get("let"); err == nil && !common.CollatableOperand(bindings) {
		return ctx, unsupported
	}
	transform, err := readComparisonKey(spec)
	if err != nil {
		return ctx, err
	}
	var filters []*types.Document
	// Inspect foreign pipelines before execution, even when the input is empty.
	pending := pipeline[:len(pipeline):len(pipeline)]
	for i := 0; i < len(pending); i++ {
		raw := pending[i]
		stage, ok := raw.(*types.Document)
		if !ok || stage.Len() != 1 {
			return ctx, unsupported
		}
		name := stage.Command()
		arg, _ := stage.Get(name)
		switch name {
		case "$match":
			filter, ok := arg.(*types.Document)
			if !ok {
				return ctx, unsupported
			}
			filters = append(filters, filter)
		case "$graphLookup":
			spec, ok := arg.(*types.Document)
			if !ok {
				return ctx, unsupported
			}
			if start, err := spec.Get("startWith"); err == nil && !common.CollatableOperand(start) {
				return ctx, unsupported
			}
			if restriction, err := spec.Get("restrictSearchWithMatch"); err == nil {
				filter, ok := restriction.(*types.Document)
				if !ok {
					return ctx, unsupported
				}
				filters = append(filters, filter)
			}
		case "$lookup", "$unionWith":
			if _, ok := arg.(string); ok && name == "$unionWith" {
				continue
			}
			spec, ok := arg.(*types.Document)
			if !ok {
				return ctx, unsupported
			}
			if bindings, err := spec.Get("let"); err == nil && !common.CollatableOperand(bindings) {
				return ctx, unsupported
			}
			if nested, err := spec.Get("pipeline"); err == nil {
				stages, ok := nested.(*types.Array)
				if !ok {
					return ctx, unsupported
				}
				for j := range stages.Len() {
					pending = append(pending, must.NotFail(stages.Get(j)))
				}
			}
		case "$facet", "$rankFusion", "$scoreFusion":
			if name != "$facet" {
				spec, ok := arg.(*types.Document)
				if !ok {
					return ctx, unsupported
				}
				if combination, err := spec.Get("combination"); err == nil && name == "$scoreFusion" {
					if options, ok := combination.(*types.Document); ok {
						if expression, err := options.Get("expression"); err == nil && !common.CollatableOperand(expression) {
							return ctx, unsupported
						}
					}
				}
				input, err := common.GetRequiredParam[*types.Document](spec, "input")
				if err != nil {
					return ctx, err
				}
				arg, err = input.Get("pipelines")
				if err != nil {
					return ctx, unsupported
				}
			}
			branches, ok := arg.(*types.Document)
			if !ok {
				return ctx, unsupported
			}
			for _, branch := range branches.Values() {
				stages, ok := branch.(*types.Array)
				if !ok {
					return ctx, unsupported
				}
				for j := range stages.Len() {
					pending = append(pending, must.NotFail(stages.Get(j)))
				}
			}
		case "$bucket", "$bucketAuto":
			spec, ok := arg.(*types.Document)
			if !ok {
				return ctx, unsupported
			}
			for _, field := range spec.Keys() {
				value := must.NotFail(spec.Get(field))
				if field == "output" {
					output, ok := value.(*types.Document)
					if !ok || !collatableGroup(output, false) {
						return ctx, unsupported
					}
				} else if !common.CollatableOperand(value) {
					return ctx, unsupported
				}
			}
		case "$geoNear":
			geo, ok := arg.(*types.Document)
			if !ok {
				return ctx, unsupported
			}
			for _, field := range []string{"near", "minDistance", "maxDistance"} {
				if value, err := geo.Get(field); err == nil && !common.CollatableOperand(value) {
					return ctx, unsupported
				}
			}
			if value, err := geo.Get("query"); err == nil {
				filter, ok := value.(*types.Document)
				if !ok {
					return ctx, unsupported
				}
				filters = append(filters, filter)
			}
		case "$vectorSearch":
			spec, ok := arg.(*types.Document)
			if !ok {
				return ctx, unsupported
			}
			if value, err := spec.Get("filter"); err == nil {
				filter, ok := value.(*types.Document)
				if !ok {
					return ctx, unsupported
				}
				filters = append(filters, filter)
			}
		case "$changeStream", "$changeStreamSplitLargeEvent", "$collStats", "$indexStats", "$listSearchIndexes",
			"$currentOp", "$listLocalSessions", "$listSessions":
			// Source options and resume tokens stay literal. Validate subsequent stages normally.
		case "$out":
			// The output namespace is literal. Only the input pipeline compares values.
		case "$merge":
			if merge, ok := arg.(*types.Document); ok {
				if bindings, err := merge.Get("let"); err == nil && !common.CollatableOperand(bindings) {
					return ctx, unsupported
				}
				mode, _ := merge.Get("whenMatched")
				if updates, ok := mode.(*types.Array); ok {
					for j := range updates.Len() {
						pending = append(pending, must.NotFail(updates.Get(j)))
					}
				}
			}
		case "$search", "$searchMeta":
			// Search uses its index analyzer and exact filters independently of collation.
		case "$sort", "$skip", "$limit", "$count", "$densify", "$unset", "$unwind", "$sample":
		case "$project", "$set", "$addFields", "$sortByCount", "$fill", "$replaceRoot", "$replaceWith", "$score", "$redact", "$documents":
			if !common.CollatableOperand(arg) {
				return ctx, unsupported
			}
		case "$setWindowFields":
			fields, ok := arg.(*types.Document)
			if !ok || !collatableWindow(fields) {
				return ctx, unsupported
			}
		case "$group":
			group, ok := arg.(*types.Document)
			if !ok || !collatableGroup(group, true) {
				return ctx, unsupported
			}
		default:
			return ctx, unsupported
		}
	}
	return common.WithReadCollation(withGeoCollation(ctx, spec), transform, filters...)
}

// collatableGroup only admits accumulators that can preserve locale semantics.
func collatableGroup(group *types.Document, hasGroupKey bool) bool {
	for _, field := range group.Keys() {
		value := must.NotFail(group.Get(field))
		if !hasGroupKey || field != "_id" {
			acc, ok := value.(*types.Document)
			if !ok || acc.Len() != 1 {
				return false
			}
			switch acc.Command() {
			case "$accumulator", "$addToSet", "$avg", "$bottom", "$bottomN", "$concatArrays", "$count",
				"$first", "$firstN", "$last", "$lastN", "$max", "$maxN", "$median", "$mergeObjects",
				"$min", "$minN", "$percentile", "$push", "$setUnion", "$stdDevPop", "$stdDevSamp",
				"$sum", "$top", "$topN":
				value = must.NotFail(acc.Get(acc.Command()))
			default:
				return false
			}
		}
		if !common.CollatableOperand(value) {
			return false
		}
	}
	return true
}

// collatableWindow checks expressions inside the window function wrappers.
// The stage parser validates function names and window bounds.
func collatableWindow(fields *types.Document) bool {
	for _, name := range fields.Keys() {
		value := must.NotFail(fields.Get(name))
		if name != "output" {
			if !common.CollatableOperand(value) {
				return false
			}
			continue
		}
		output, ok := value.(*types.Document)
		if !ok {
			return false
		}
		for _, field := range output.Keys() {
			spec, ok := must.NotFail(output.Get(field)).(*types.Document)
			if !ok {
				return false
			}
			for _, op := range spec.Keys() {
				if !common.CollatableOperand(must.NotFail(spec.Get(op))) {
					return false
				}
			}
		}
	}
	return true
}

func withGeoCollation(ctx context.Context, spec *types.Document) context.Context {
	if spec == nil {
		return ctx
	}
	return stages.WithGeoIndexCollation(ctx, func(index *types.Document) bool { return indexCollationsEqual(index, spec) })
}
