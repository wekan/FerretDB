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
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/build/version"
	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/stages"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgExplain implements `explain` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgExplain(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	document, err := opMsgDocument(msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	raw, _ := document.Get("explain")
	inner, _ := raw.(*types.Document)
	if err := authorizeReadSources(connCtx, inner); err != nil {
		return nil, err
	}
	switch inner.Command() {
	case "insert", "delete", "update", "findAndModify", "findandmodify", "aggregate":
		write := inner.Command() != "aggregate"
		var destination string
		if write {
			destination, err = common.GetRequiredParam[string](document, "$db")
			if err != nil {
				return nil, err
			}
		}
		if err := checkValidationBypass(connCtx, inner, destination); err != nil {
			return nil, err
		}
		if write && !common.HasDatabaseRole(connCtx, destination, true) {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "Not authorized to explain a write")
		}
	}
	params, err := common.GetExplainParams(document, h.L)
	if err != nil {
		return nil, err
	}

	return runExplainWithTimeout(connCtx, params.MaxTimeMS, func(ctx context.Context) (*wire.OpMsg, error) {
		return h.explainCommand(backends.WithoutIndexAccessTracking(ctx), document.Command(), params)
	})
}

// runExplainWithTimeout applies only the outer command's deadline.
func runExplainWithTimeout(ctx context.Context, maxTimeMS int64, run func(context.Context) (*wire.OpMsg, error)) (*wire.OpMsg, error) {
	if maxTimeMS == 0 {
		return run(ctx)
	}

	expired := handlererrors.NewCommandErrorMsg(handlererrors.ErrMaxTimeMSExpired, "operation exceeded time limit")
	ctx, cancel := context.WithTimeoutCause(ctx, time.Duration(maxTimeMS)*time.Millisecond, expired)
	defer cancel()

	reply, err := run(ctx)
	if context.Cause(ctx) == expired {
		return nil, expired
	}
	return reply, err
}

// explainCommand plans and optionally executes the nested command with the explain deadline.
func (h *Handler) explainCommand(connCtx context.Context, command string, params *common.ExplainParams) (*wire.OpMsg, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	serverInfo := must.NotFail(types.NewDocument(
		"host", hostname,
		"version", version.Get().MongoDBVersion,
		"gitVersion", version.Get().Commit,

		// our extensions
		"ferretdbVersion", version.Get().Version,
	))

	cmd := params.Command
	switch cmd.Command() {
	case "count", "distinct":
		connCtx, err = legacyReadCollation(connCtx, cmd, params.Filter)
		if err != nil {
			return nil, err
		}
	}

	var aggregateVars *types.Document
	var localeAggregate bool
	if params.Aggregate {
		spec, err := parseCommandCollation(cmd)
		if err != nil {
			return nil, err
		}
		localeAggregate = spec != nil
		if localeAggregate {
			// Write-stage explains validate their own collation options.
			n := len(params.StagesDocs)
			if n > 0 && isLocaleSensitivePlan(params.StagesDocs[0].(*types.Document)) {
				connCtx, err = aggregateReadCollation(connCtx, cmd, params.StagesDocs, spec)
				if err != nil {
					return nil, err
				}
			} else if transform, err := readComparisonKey(spec); err == nil {
				connCtx = aggregations.WithCollation(withGeoCollation(connCtx, spec), transform)
			}
		}
		bindings, err := aggregateCommandBindings(connCtx, cmd)
		if err != nil {
			return nil, err
		}
		aggregateVars = bindings
	}

	watching := params.Aggregate && len(params.StagesDocs) != 0 && params.StagesDocs[0].(*types.Document).Has("$changeStream")
	if params.Aggregate {
		for i, stage := range params.StagesDocs {
			if err := validateChangeStreamStage(stage.(*types.Document), i, len(params.StagesDocs), watching); err != nil {
				return nil, err
			}
		}
	}
	if watching {
		opts, err := parseChangeStream(connCtx, params.StagesDocs)
		if err != nil {
			return nil, err
		}
		if err := validateChangeStreamNamespace(params.DB, params.Collection, !params.Collectionless, opts.allChangesForCluster); err != nil {
			return nil, err
		}
		if params.Verbosity == "queryPlanner" && opts.resumeToken != nil {
			if _, _, _, _, err := parseChangeToken(opts.resumeToken); err != nil {
				return nil, err
			}
		}
	}

	db, err := h.b.Database(params.DB)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			msg := fmt.Sprintf("Invalid namespace specified '%s.%s'", params.DB, params.Collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, command)
		}

		return nil, lazyerrors.Error(err)
	}

	if params.Collectionless {
		return h.explainCollectionlessAggregate(connCtx, db, params, serverInfo, aggregateVars)
	}

	coll, err := db.Collection(params.Collection)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
			msg := fmt.Sprintf("Invalid collection name: %s", params.Collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, command)
		}

		return nil, lazyerrors.Error(err)
	}

	if params.Count != nil || cmd.Command() == "distinct" {
		if err := validateLegacySystemVariables(connCtx, params.Filter); err != nil {
			return nil, err
		}
	}
	qp := new(backends.ExplainParams)

	if params.Aggregate {
		if _, err := aggregateBatchSize(cmd); err != nil {
			return nil, err
		}
		params.Filter, params.Sort = aggregations.GetPushdownQuery(params.StagesDocs)
		if len(params.StagesDocs) == 0 || !params.StagesDocs[0].(*types.Document).Has("$geoNear") {
			hint, _ := cmd.Get("hint")
			if err := validateTextIndexHint(params.Filter, hint); err != nil {
				return nil, err
			}
			if qp.IndexHint, err = readIndexHint(hint); err != nil {
				return nil, err
			}
		}
		params.Sort = common.AggregationPushdownSort(params.Sort, params.Filter)
	}

	var deleteOp *common.Delete
	if params.Delete != nil {
		deleteOp = &params.Delete.Deletes[0]

		vars, err := h.writeCommandBindings(connCtx, cmd, params.Delete.Let)
		if err != nil {
			return nil, err
		}
		connCtx, err = deleteCollation(connCtx, deleteOp)
		if err != nil {
			return nil, err
		}
		if vars.Len() != 0 {
			deleteOp.Filter, err = stages.BindQueryExpressionsContext(connCtx, deleteOp.Filter, vars)
			if err != nil {
				return nil, err
			}
		}
		if err := common.ValidateMatchFilter(deleteOp.Filter); err != nil {
			return nil, err
		}
		params.Filter = deleteOp.Filter
	}

	var updateOriginalFilter *types.Document
	if params.Update != nil {
		if err := h.validateMultiReplacement(connCtx, params.Update); err != nil {
			return nil, err
		}
		prepared, err := h.prepareUpdates(connCtx, cmd, params.Update)
		if err != nil {
			return nil, err
		}
		if prepared[0].err != nil {
			return nil, prepared[0].err
		}
		connCtx = prepared[0].ctx
		updateOriginalFilter = prepared[0].originalFilter
		params.Filter = params.Update.Updates[0].Filter
	}

	var famPipeline []aggregations.Stage
	if params.FindAndModify != nil {
		connCtx, err = findAndModifyCollation(connCtx, cmd, params.FindAndModify)
		if err != nil {
			return nil, err
		}
		famPipeline, err = h.prepareFindAndModify(connCtx, cmd, params.FindAndModify)
		if err != nil {
			return nil, err
		}
		params.Filter = params.FindAndModify.Query
	}
	switch {
	case deleteOp != nil:
		qp.IndexHint = deleteOp.Hint
	case params.Update != nil:
		qp.IndexHint = params.Update.Updates[0].Hint
	case params.FindAndModify != nil:
		qp.IndexHint = params.FindAndModify.Hint
	case cmd.Command() == "distinct":
		hint, _ := cmd.Get("hint")
		qp.IndexHint, err = distinctHint(hint, params.Filter)
		if err != nil {
			return nil, err
		}
	}
	writeCommand := deleteOp != nil || params.Update != nil || params.FindAndModify != nil

	// Aggregate execution validates its stages separately. A locale
	// filter must not appear as a binary lookup in its storage plan.
	if !h.DisablePushdown && !common.HasReadCollation(connCtx) && !localeAggregate {
		qp.Filter = params.Filter
	}

	if !writeCommand && !h.EnableNestedPushdown && !h.NestedPushdownSuperset && qp.Filter != nil {
		qp.Filter = qp.Filter.DeepCopy()

		for _, k := range qp.Filter.Keys() {
			if !strings.ContainsRune(k, '.') {
				continue
			}

			qp.Filter.Remove(k)
		}
	}

	if cmd.Command() == "find" {
		params.Sort, _, err = common.ValidateFindSort(params.Sort, params.Filter)
	} else {
		params.Sort, err = common.ValidateSortDocument(params.Sort)
	}
	if err != nil {
		var pathErr *types.PathError
		if errors.As(err, &pathErr) && pathErr.Code() == types.ErrPathElementEmpty {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrPathContainsEmptyElement,
				"Empty field names in path are not allowed",
				command,
			)
		}

		return nil, err
	}

	var cList *backends.ListCollectionsResult

	collectionParam := backends.ListCollectionsParams{Name: params.Collection}
	if cList, err = db.ListCollections(connCtx, &collectionParam); err != nil {
		return nil, err
	}

	var cInfo backends.CollectionInfo

	if len(cList.Collections) > 0 {
		cInfo = cList.Collections[0]
	}

	var find *common.FindParams
	var findQuery *backends.QueryParams
	var findNear aggregations.Stage
	if cmd.Command() == "find" {
		if find, err = h.parseFindParams(connCtx, cmd); err != nil {
			return nil, err
		}
		if params.Verbosity == "queryPlanner" {
			if _, err := common.LoadTextIndex(connCtx, coll, find.Filter); err != nil {
				return nil, err
			}
		}
		if find.Tailable && !cInfo.Capped() {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
				"tailable cursor requested on non capped collection", "tailable")
		}
		find.PointLookupSort = cInfo.TimeSeries == nil && !cInfo.TimeSeriesBucket && permitsPointLookupSort(cmd, find)
		if findQuery, err = h.makeFindQueryParams(connCtx, find, &cInfo); err != nil {
			return nil, err
		}
		if err := h.planFindIndex(connCtx, coll, findQuery, find, &cInfo); err != nil {
			return nil, err
		}
		var filter *types.Document
		if findNear, filter, err = stages.PlanFindGeoNear(geoFindContext(connCtx, find), coll, find); err != nil {
			return nil, err
		}
		if findNear != nil {
			findQuery = &backends.QueryParams{Operation: "find", Comment: findQuery.Comment}
			find.Filter = filter
			find.PointLookupSort = false
		}
		qp.Filter, qp.Sort, qp.Limit, qp.IndexHint = findQuery.Filter, findQuery.Sort, findQuery.Limit, findQuery.IndexHint
		qp.Min, qp.Max = findQuery.Min, findQuery.Max
		qp.SparseFilter = findQuery.SparseFilter
	} else {
		switch {
		case h.DisablePushdown || writeCommand:
			// No natural sort pushdown.
		case params.Sort.Len() == 0 && cInfo.Capped():
			// Pushdown default recordID sorting for capped collections
			qp.Sort = must.NotFail(types.NewDocument("$natural", int64(1)))
		case params.Sort.Len() == 1:
			if params.Sort.Keys()[0] != "$natural" {
				break
			}

			if !cInfo.Capped() {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrNotImplemented,
					"$natural sort for non-capped collection is not supported.",
					"explain",
				)
			}

			qp.Sort = params.Sort
		}

		// Limit pushdown is not applied if:
		//  - pushdown is disabled;
		//  - `filter` is set, it must fetch all documents to filter them in memory;
		//  - `sort` is set, it must fetch all documents and sort them in memory;
		//  - `skip` is non-zero value, skip pushdown is not supported yet.
		if !writeCommand && cmd.Command() != "count" && !h.DisablePushdown && params.Filter.Len() == 0 && params.Sort.Len() == 0 && params.Skip == 0 {
			qp.Limit = params.Limit
		}
	}

	if params.Count != nil {
		if err := validateTextIndexHint(params.Count.Filter, params.Count.Hint); err != nil {
			return nil, err
		}
		if params.Verbosity == "queryPlanner" {
			if _, err := common.LoadTextIndex(connCtx, coll, params.Count.Filter); err != nil {
				return nil, err
			}
		}
		if qp.IndexHint, err = readIndexHint(params.Count.Hint); err != nil {
			return nil, err
		}
	}

	res, err := coll.Explain(connCtx, qp)
	if err != nil {
		return nil, lazyerrors.Error(indexHintError(err))
	}

	if find != nil && find.Hint == nil && find.Collation != nil && findQuery.IndexHint != nil {
		res.QueryPlanner.Set("collatedIndex", findQuery.IndexHint)
	}
	reply := must.NotFail(types.NewDocument(
		"queryPlanner", res.QueryPlanner,
		"explainVersion", "1",
		"command", cmd,
		"serverInfo", serverInfo,

		// our extensions
		// TODO https://github.com/FerretDB/FerretDB/issues/3235
		"filterPushdown", res.FilterPushdown,
		"sortPushdown", res.SortPushdown,
		"limitPushdown", res.LimitPushdown,

		"ok", float64(1),
	))
	if find != nil && params.Verbosity != "queryPlanner" {
		stats, err := h.explainFindExecution(connCtx, coll, find, findQuery, findNear)
		if err != nil {
			return nil, err
		}
		reply.Set("executionStats", stats)
	} else if cmd.Command() == "count" && params.Verbosity != "queryPlanner" {
		start := time.Now()
		var reads explainReadStats
		count, err := h.executeCount(connCtx, coll, params.Count, &reads)
		if err != nil {
			return nil, err
		}

		stage := "COUNT"
		switch {
		case len(cList.Collections) == 0:
			count.skipped = 0
		case count.fast:
			stage = "RECORD_STORE_FAST_COUNT"
		}
		stats := must.NotFail(types.NewDocument(
			"executionSuccess", true,
			"nReturned", int64(0),
			"executionTimeMillis", time.Since(start).Milliseconds(),
			"executionStages", must.NotFail(types.NewDocument(
				"stage", stage,
				"nReturned", int64(0),
				"nCounted", count.counted,
				"nSkipped", count.skipped,
			)),
		))
		reads.addTo(stats)
		reply.Set("executionStats", stats)
	} else if deleteOp != nil && params.Verbosity != "queryPlanner" {
		start := time.Now()
		var matched int64
		if err := h.visitDeleteMatches(connCtx, coll, deleteOp, func(*types.Document, bool) { matched++ }); err != nil {
			return nil, err
		}

		stage := "BATCHED_DELETE"
		if deleteOp.Limited {
			stage = "DELETE"
		}
		stats := explainExecutionSummary(0, start)
		stats.Set("executionStages", must.NotFail(types.NewDocument(
			"stage", stage,
			"nReturned", int64(0),
			"nWouldDelete", matched,
		)))
		reply.Set("executionStats", stats)
	} else if params.Update != nil && params.Verbosity != "queryPlanner" {
		stats, err := h.explainUpdateExecution(connCtx, coll, &params.Update.Updates[0], updateOriginalFilter)
		if err != nil {
			return nil, handleUpdateError(params.DB, params.Collection, "update", err)
		}
		reply.Set("executionStats", stats)
	} else if params.FindAndModify != nil && params.Verbosity != "queryPlanner" {
		stats, err := h.explainFindAndModify(connCtx, params.FindAndModify, famPipeline)
		if err != nil {
			return nil, handleUpdateError(params.DB, params.Collection, "findAndModify", err)
		}
		reply.Set("executionStats", stats)
	} else if cmd.Command() == "distinct" && params.Verbosity != "queryPlanner" {
		start := time.Now()
		var reads explainReadStats
		_, returned, err := h.executeDistinct(connCtx, coll, params.DistinctKey, params.Filter, qp.IndexHint, &reads)
		if err != nil {
			return nil, err
		}
		stats := explainExecutionSummary(returned, start)
		reads.addTo(stats)
		reply.Set("executionStats", stats)
	} else if params.Aggregate {
		if err := h.explainAggregatePipeline(connCtx, db, reply, params, aggregateVars); err != nil {
			return nil, err
		}
	}

	return documentOpMsg(reply)
}

// explainCollectionlessAggregate reports pipeline stages without consulting a collection planner.
func (h *Handler) explainCollectionlessAggregate(ctx context.Context, db backends.Database, params *common.ExplainParams, serverInfo, vars *types.Document) (*wire.OpMsg, error) {
	first := ""
	if len(params.StagesDocs) != 0 {
		first = params.StagesDocs[0].(*types.Document).Command()
	}
	switch first {
	case "$currentOp", "$listLocalSessions", "$listSessions", "$changeStream":
		// These sources do not require a leading $documents stage.
	default:
		if _, err := stages.CollectionlessSource(params.StagesDocs, true); err != nil {
			return nil, err
		}
	}
	if _, err := aggregateBatchSize(params.Command); err != nil {
		return nil, err
	}
	reply := must.NotFail(types.NewDocument(
		"stages", must.NotFail(types.NewArray(params.StagesDocs...)),
		"explainVersion", "1",
		"command", params.Command,
		"serverInfo", serverInfo,
		"ok", float64(1),
	))
	if err := h.explainAggregatePipeline(ctx, db, reply, params, vars); err != nil {
		return nil, err
	}
	if first == "$documents" && params.Verbosity == "queryPlanner" {
		source := params.StagesDocs[0].(*types.Document).DeepCopy()
		if referencesSystemVariables(source) {
			pipeline := []any{source}
			if err := h.bindPipelineSystemVariables(ctx, pipeline); err != nil {
				return nil, err
			}
			source = pipeline[0].(*types.Document)
		}
		expr, err := documentsExplainExpression(ctx, must.NotFail(source.Get("$documents")), vars)
		if err != nil {
			return nil, err
		}
		report := must.NotFail(reply.Get("stages")).(*types.Array)
		expanded, err := expandDocumentsExplain(ctx, report, documentsExplainSource(expr), nil, 0)
		if err != nil {
			return nil, err
		}
		reply.Set("stages", expanded)
	}
	return documentOpMsg(reply)
}

// documentsExplainExpression folds constants while preserving runtime expressions.
func documentsExplainExpression(ctx context.Context, expr any, vars *types.Document) (any, error) {
	// Fall back to the submitted expression on optimization errors only.
	bound, err := operators.BindLookupExpressionContext(ctx, expr, vars)
	if err != nil {
		return expr, ctx.Err()
	}
	folded, constant, err := operators.FoldConstantExpressionContext(ctx, bound)
	if err != nil {
		return bound, ctx.Err()
	}
	if constant {
		if evaluated, err := operators.EvaluateWithoutInputContext(ctx, folded, vars); err == nil {
			return must.NotFail(types.NewDocument("$const", evaluated)), ctx.Err()
		}
	}
	return folded, ctx.Err()
}

// documentsExplainSource expands the logical inline source for display.
func documentsExplainSource(expr any) *types.Array {
	const field = "_tempDocumentsField"
	const path = "$" + field
	return must.NotFail(types.NewArray(
		must.NotFail(types.NewDocument("$queue", must.NotFail(types.NewArray(types.MakeDocument(0))))),
		must.NotFail(types.NewDocument("$project", must.NotFail(types.NewDocument("_id", true, field, expr)))),
		must.NotFail(types.NewDocument("$unwind", must.NotFail(types.NewDocument("path", path)))),
		must.NotFail(types.NewDocument("$replaceRoot", must.NotFail(types.NewDocument("newRoot", path)))),
	))
}

// expandDocumentsExplain substitutes the source's logical stages and keeps
// execution metrics for the rest of the submitted pipeline.
func expandDocumentsExplain(ctx context.Context, report, source *types.Array, measured *aggregations.StageExecutionStats, invocations int64) (*types.Array, error) {
	if measured != nil {
		for i := 0; i < source.Len(); i++ {
			stage := must.NotFail(source.Get(i)).(*types.Document)
			returned := measured.Returned
			elapsed := int64(0)
			switch i {
			case 0:
				stage.Set("$queue", types.MakeArray(0))
				returned = invocations
			case 1:
				returned = invocations
				elapsed = measured.Elapsed.Milliseconds()
			}
			stage.Set("nReturned", returned)
			stage.Set("executionTimeMillisEstimate", elapsed)
		}
	}
	for i := 1; i < report.Len(); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		source.Append(must.NotFail(report.Get(i)))
	}
	return source, ctx.Err()
}

// inlineUnionSource recognizes the original source stage without changing the branch.
func inlineUnionSource(ctx context.Context, pipeline *types.Array, vars *types.Document) (*types.Array, error) {
	first, _ := pipeline.Get(0)
	stage, ok := first.(*types.Document)
	if !ok || !stage.Has("$documents") {
		return nil, ctx.Err()
	}
	expr, err := documentsExplainExpression(ctx, must.NotFail(stage.Get("$documents")), vars)
	if err != nil {
		return nil, err
	}
	return documentsExplainSource(expr), nil
}

// expandUnionPlans expands source plans for unmeasured branches, including skipped
// branches and planner-only explains. Measured branches are already expanded.
func expandUnionPlans(ctx context.Context, pipeline *types.Array, vars *types.Document) (*types.Array, bool, error) {
	var rewritten *types.Array
	for i := 0; i < pipeline.Len(); i++ {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		stage, ok := must.NotFail(pipeline.Get(i)).(*types.Document)
		if !ok || stage.Len() == 0 {
			continue
		}
		name := stage.Command()
		switch name {
		case "$lookup", "$unionWith", "$facet":
		default:
			continue
		}
		var updated *types.Document
		raw, _ := stage.Get(name)
		spec, ok := raw.(*types.Document)
		if !ok {
			continue
		}
		branchVars := vars
		keys := []string{"pipeline"}
		switch name {
		case "$lookup":
			branchVars = nil
		case "$facet":
			keys = spec.Keys()
		}
		for _, key := range keys {
			raw, _ := spec.Get(key)
			branch, ok := raw.(*types.Array)
			if !ok {
				continue
			}
			expanded, changed, err := expandUnionPlans(ctx, branch, branchVars)
			if err != nil {
				return nil, false, err
			}
			if name == "$unionWith" {
				source, err := inlineUnionSource(ctx, branch, branchVars)
				if err != nil {
					return nil, false, err
				}
				if source != nil {
					expanded, err = expandDocumentsExplain(ctx, expanded, source, nil, 0)
					if err != nil {
						return nil, false, err
					}
					changed = true
				}
			}
			if changed {
				if updated == nil {
					updated = stage.DeepCopy()
				}
				must.NotFail(updated.Get(name)).(*types.Document).Set(key, expanded)
			}
		}
		if updated != nil {
			if rewritten == nil {
				rewritten = pipeline.DeepCopy()
			}
			must.NoError(rewritten.Set(i, updated))
		}
	}
	if rewritten == nil {
		return pipeline, false, ctx.Err()
	}
	return rewritten, true, ctx.Err()
}

// setAggregateExecutionStats attaches the measured stage plan and execution summary.
func setAggregateExecutionStats(reply, stats *types.Document) {
	if measured := stats.Remove("stages"); measured != nil {
		reply.Set("stages", measured)
	}
	reply.Set("executionStats", stats)
}

// aggregateExecutionStats runs an aggregation in explain mode and decodes its summary.
func (h *Handler) aggregateExecutionStats(ctx context.Context, command *types.Document) (*types.Document, error) {
	response, err := h.runAggregate(ctx, command, true, false)
	if err != nil {
		return nil, err
	}
	return opMsgDocument(response)
}

// setUnmeasuredUnionPlans adds expanded union source plans to an explain reply.
func setUnmeasuredUnionPlans(ctx context.Context, reply *types.Document, params *common.ExplainParams, vars *types.Document) error {
	raw, _ := reply.Get("stages")
	pipeline, ok := raw.(*types.Array)
	if !ok {
		pipeline = must.NotFail(types.NewArray(params.StagesDocs...))
	}
	expanded, changed, err := expandUnionPlans(ctx, pipeline, vars)
	if err != nil {
		return err
	}
	if changed {
		reply.Set("stages", expanded)
	}
	return nil
}

// explainAggregatePipeline executes only the finite, read-only part of a pipeline.
func (h *Handler) explainAggregatePipeline(ctx context.Context, db backends.Database, reply *types.Document, params *common.ExplainParams, vars *types.Document) error {
	collation, err := parseCommandCollation(params.Command)
	if err != nil {
		return err
	}

	var terminal *types.Document
	var stream bool
	for i, raw := range params.StagesDocs {
		stage := raw.(*types.Document) // GetExplainParams checks stage types.
		if err := stages.ValidateTextMatchPosition(stage, i == 0); err != nil {
			return err
		}
		if err := stages.ValidateGeoNearPosition(stage, i == 0); err != nil {
			return err
		}
		if stage.Has("$changeStream") {
			stream = true
		}
		name, err := aggregationWriteStage(stage, i == len(params.StagesDocs)-1)
		if err != nil {
			return err
		}
		if name != "" {
			if err := h.validateAggregationWriteTarget(ctx, name, must.NotFail(stage.Get(name)), params.Command, collation); err != nil {
				return err
			}
			terminal = stage
		}
	}

	if stream || terminal != nil {
		reply.Set("stages", must.NotFail(types.NewArray(params.StagesDocs...)))
	}
	scope := aggregateVariableScope(vars)
	for _, raw := range params.StagesDocs {
		stage := raw.(*types.Document)
		// The window parser checks constant bounds during explain. Bind a
		// working copy so plan rendering retains the submitted expressions.
		if stage.Command() == "$setWindowFields" && vars.Len() != 0 {
			copyStage := []any{stage}
			if err := stages.BindPipelineConstants(ctx, copyStage, vars); err != nil {
				return err
			}
			stage = copyStage[0].(*types.Document)
		}
		if err := stages.ValidateStageForExplain(ctx, stage, scope); err != nil {
			return err
		}
	}
	if stream || params.Verbosity == "queryPlanner" {
		// Folding replaces stages. Keep the submitted pipeline for plan rendering.
		pipeline := slices.Clone(params.StagesDocs)
		if referencesSystemVariables(params.Command) {
			if err := h.bindPipelineSystemVariables(ctx, pipeline); err != nil {
				return err
			}
		}
		if err := optimizeAggregateConstants(ctx, pipeline, vars); err != nil {
			return err
		}
		if err := stages.ResolveGeoNearConstants(ctx, pipeline, vars); err != nil {
			return err
		}
		var geoHint any
		if len(pipeline) != 0 && pipeline[0].(*types.Document).Has("$geoNear") {
			rawHint, _ := params.Command.Get("hint")
			geoHint, err = readGeoNearHint(rawHint)
			if err != nil {
				return err
			}
		}
		if err := stages.ValidateGeoNearPlan(ctx, pipeline, params.Collection, geoHint, vars, aggregateIndexLister(db), aggregateSource(db, nil, nil)); err != nil {
			return err
		}
		if err := setUnmeasuredUnionPlans(ctx, reply, params, vars); err != nil {
			return err
		}
		if stream && params.Verbosity != "queryPlanner" {
			return h.explainChangeStreamExecution(ctx, db, reply, params, pipeline)
		}
		return nil
	}

	cmd := params.Command
	if terminal != nil {
		// Strip the write stage before handing the command to the normal executor.
		cmd = cmd.DeepCopy()
		cmd.Set("pipeline", must.NotFail(types.NewArray(params.StagesDocs[:len(params.StagesDocs)-1]...)))
	}
	stats, err := h.aggregateExecutionStats(ctx, cmd)
	if err != nil {
		return err
	}
	if terminal != nil {
		report, _ := stats.Get("stages")
		stageReport, ok := report.(*types.Array)
		if !ok {
			// With no read stages, the measured execution is the collection cursor.
			stageReport = must.NotFail(types.NewArray(must.NotFail(types.NewDocument(
				"$cursor", must.NotFail(types.NewDocument("executionStats", stats.DeepCopy())),
				"nReturned", must.NotFail(stats.Get("nReturned")),
				"executionTimeMillisEstimate", must.NotFail(stats.Get("executionTimeMillis")),
			))))
			stats.Set("stages", stageReport)
		}
		sink := terminal.DeepCopy()
		sink.Set("nReturned", int64(0))
		sink.Set("executionTimeMillisEstimate", int64(0))
		stageReport.Append(sink)
		stats.Set("nReturned", int64(0))
	}
	setAggregateExecutionStats(reply, stats)
	return setUnmeasuredUnionPlans(ctx, reply, params, vars)
}

// explainFindAndModify reports the chosen write and whether it would return a document.
func (h *Handler) explainFindAndModify(ctx context.Context, params *common.FindAndModifyParams, pipeline []aggregations.Stage) (*types.Document, error) {
	start := time.Now()
	res, err := h.findAndModifyDocument(ctx, params, pipeline, true)
	if err != nil {
		return nil, err
	}
	var returned int64
	if res.value != types.Null {
		returned = 1
	}
	stage := must.NotFail(types.NewDocument("nReturned", returned))
	if params.Remove {
		stage.Set("stage", "DELETE")
		stage.Set("nWouldDelete", int64(res.modified))
	} else {
		var matched, upserted int64
		if res.updateExisting == true {
			matched = 1
		}
		if res.upserted != nil {
			upserted = 1
		}
		stage.Set("stage", "UPDATE")
		stage.Set("nMatched", matched)
		stage.Set("nWouldModify", matched)
		stage.Set("nWouldUpsert", upserted)
	}
	stats := explainExecutionSummary(returned, start)
	stats.Set("executionStages", stage)
	return stats, nil
}

// explainUpdateExecution selects and evaluates updates without persisting them.
func (h *Handler) explainUpdateExecution(ctx context.Context, coll backends.Collection, update *common.Update, originalFilter *types.Document) (*types.Document, error) {
	start := time.Now()

	indexChecks, err := common.LoadIndexChecks(ctx, coll)
	if err != nil {
		return nil, err
	}
	qp := backends.QueryParams{IndexHint: update.Hint}
	if !h.DisablePushdown && !common.HasReadCollation(ctx) {
		qp.Filter = update.Filter
	}
	res, err := coll.Query(ctx, &qp)
	if err != nil {
		return nil, err
	}
	closer := iterator.NewMultiCloser(res.Iter)
	defer closer.Close()

	if res.TimeSeries != nil {
		if message := timeSeriesUpdateRestriction(res.TimeSeries, update, originalFilter); message != "" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, message)
		}
	}
	ctx, err = common.BindTextIndex(ctx, coll, update.Filter)
	if err != nil {
		return nil, err
	}
	iter := common.FilterIterator(ctx, res.Iter, closer, update.Filter)
	if !update.Multi {
		iter = common.LimitIterator(iter, closer, 1)
	}
	result, err := common.ExplainUpdateDocument(ctx, "update", iter, update, indexChecks)
	if err != nil {
		return nil, err
	}

	var upserted int64
	if result.Upserted.Doc != nil {
		upserted = 1
	}
	stats := explainExecutionSummary(0, start)
	stats.Set("executionStages", must.NotFail(types.NewDocument(
		"stage", "UPDATE",
		"nReturned", int64(0),
		"nMatched", int64(result.Matched.Count),
		// MongoDB counts a matched no-op as a would-modify during explain.
		"nWouldModify", int64(result.Matched.Count),
		"nWouldUpsert", upserted,
	)))
	return stats, nil
}

type explainReadStats struct {
	candidates int64
	plan       backends.QueryPlanStats
}

func (s *explainReadStats) addTo(reply *types.Document) {
	reply.Set("nCandidatesRead", s.candidates)
	if s.plan.IndexesUsed != nil {
		indexes := types.MakeArray(len(s.plan.IndexesUsed))
		for _, name := range s.plan.IndexesUsed {
			indexes.Append(name)
		}
		reply.Set("indexesUsed", indexes)
	}
}

// explainChangeStreamExecution measures the initial batch without creating a cursor.
func (h *Handler) explainChangeStreamExecution(ctx context.Context, db backends.Database, reply *types.Document, params *common.ExplainParams, pipeline []any) error {
	opts, err := parseChangeStream(ctx, pipeline)
	if err != nil {
		return err
	}
	batchSize, err := aggregateBatchSize(params.Command)
	if err != nil {
		return err
	}
	start := time.Now()
	name := params.Collection
	var coll backends.Collection
	if params.Collectionless {
		name = backends.DatabaseChangeJournalNamespace
	} else if coll, err = db.Collection(name); err != nil {
		return err
	}
	stream, err := h.prepareChangeStream(ctx, params.DB, name, db, coll, opts)
	if err != nil {
		return err
	}
	through := stream.journal.Position()
	stream.readThrough = &through
	stream.stageStats = make([]aggregations.StageExecutionStats, len(opts.pipeline))
	stream.sourceStats = new(aggregations.StageExecutionStats)
	if opts.splitLargeEvents {
		stream.splitStats = new(aggregations.StageExecutionStats)
	}
	batch, err := stream.readBatch(ctx, batchSize, 0)
	if err != nil {
		return err
	}
	stats := explainExecutionSummary(int64(batch.documents.Len()), start)
	stats.Set("nJournalRecordsExamined", batch.recordsExamined)
	report := types.MakeArray(len(params.StagesDocs))
	pipelineStats := stream.stageStats
	for i, stage := range params.StagesDocs {
		doc := stage.(*types.Document).DeepCopy()
		var measured *aggregations.StageExecutionStats
		switch {
		case i == 0:
			measured = stream.sourceStats
		case doc.Has("$changeStreamSplitLargeEvent"):
			measured = stream.splitStats
		default:
			measured = &pipelineStats[0]
			pipelineStats = pipelineStats[1:]
		}
		doc.Set("nReturned", measured.Returned)
		doc.Set("executionTimeMillisEstimate", measured.Elapsed.Milliseconds())
		report.Append(doc)
	}
	reply.Set("stages", report)
	reply.Set("executionStats", stats)
	return nil
}

// explainFindExecution consumes a find without registering a client cursor.
func (h *Handler) explainFindExecution(ctx context.Context, coll backends.Collection, find *common.FindParams, qp *backends.QueryParams, near aggregations.Stage) (*types.Document, error) {
	if find.MaxTimeMS > 0 {
		timeout := min(find.MaxTimeMS, math.MaxInt64/int64(time.Millisecond))
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(timeout)*time.Millisecond)
		defer cancel()
	}

	start := time.Now()
	var reads explainReadStats
	qp.PlanStats = &reads.plan
	ctx, err := common.BindTextIndex(ctx, coll, find.Filter)
	if err != nil {
		return nil, err
	}

	res, err := coll.Query(ctx, qp)
	if err != nil {
		return nil, handleMaxTimeMSError(indexHintError(err), find.MaxTimeMS, "find")
	}
	closer := iterator.NewMultiCloser()
	defer closer.Close()
	iter, err := h.makeFindIterWithStage(ctx, iterator.WithCount(res.Iter, &reads.candidates), closer, find, res.Ordered, near)
	if err != nil {
		return nil, handleMaxTimeMSError(indexHintError(err), find.MaxTimeMS, "find")
	}

	returned, err := countExplainResults(iter)
	if err != nil {
		return nil, handleMaxTimeMSError(indexHintError(err), find.MaxTimeMS, "find")
	}
	stats := explainExecutionSummary(returned, start)
	reads.addTo(stats)
	return stats, nil
}

// countExplainResults drains the pipeline without materializing its output.
func countExplainResults(iter types.DocumentsIterator) (int64, error) {
	var returned int64
	for {
		_, _, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return returned, nil
		}
		if err != nil {
			return 0, err
		}
		returned++
	}
}

func explainExecutionSummary(returned int64, start time.Time) *types.Document {
	return must.NotFail(types.NewDocument(
		"executionSuccess", true,
		"nReturned", returned,
		"executionTimeMillis", time.Since(start).Milliseconds(),
	))
}

func isLocaleSensitivePlan(first *types.Document) bool {
	switch first.Command() {
	case "$geoNear", "$rankFusion", "$scoreFusion", "$changeStream", "$collStats", "$indexStats",
		"$listSearchIndexes", "$currentOp", "$listLocalSessions", "$listSessions":
		return true
	}
	return false
}
