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
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/FerretDB/wire"
	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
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
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type changeStreamOptions struct {
	matchCollectionUUID  bool
	fullDocument         string
	beforeChange         string
	resumeToken          *types.Document
	startAfter           bool
	startAt              *types.Timestamp
	imagePreFilters      []*types.Document
	pipeline             []aggregations.Stage
	splitLargeEvents     bool
	showExpandedEvents   bool
	allChangesForCluster bool
}

type changeStreamCursor struct {
	mu            sync.Mutex
	ctx           context.Context
	journal       backends.ChangeJournal
	collection    backends.Collection
	backend       backends.Backend
	database      backends.Database
	namespace     *types.Document
	options       changeStreamOptions
	position      int64
	operationTime types.Timestamp
	fragment      int
	pending       []sizedChangeEvent
	sourceStats   *aggregations.StageExecutionStats
	splitStats    *aggregations.StageExecutionStats
	stageStats    []aggregations.StageExecutionStats
	readThrough   *int64 // limits explain to the journal snapshot opened for planning
	exhausted     bool
}

type changeBatch struct {
	recordsExamined int64
	documents       *types.Array
	token           *types.Document
	operationTime   types.Timestamp
	exhausted       bool
}

// validateChangeStreamStage checks placement and the split stage specification.
func validateChangeStreamStage(stage *types.Document, index, length int, watching bool) error {
	if stage.Len() != 1 {
		return nil
	}
	if index != 0 && stage.Has("$changeStream") {
		return changeStreamError(handlererrors.ErrorCode(40602), "$changeStream is only valid as the first stage in a pipeline")
	}
	if stage.Has("$changeStreamSplitLargeEvent") {
		value, _ := stage.Get("$changeStreamSplitLargeEvent")
		spec, ok := value.(*types.Document)
		switch {
		case !ok || spec.Len() != 0:
			return changeStreamError(handlererrors.ErrChangeStreamSplitSpec, "$changeStreamSplitLargeEvent spec should be an empty object")
		case !watching:
			return changeStreamError(handlererrors.ErrIllegalOperation, "$changeStreamSplitLargeEvent can only be used in a $changeStream pipeline")
		case index != length-1:
			return changeStreamError(handlererrors.ErrChangeStreamSplitPosition, "$changeStreamSplitLargeEvent must be the last stage in the pipeline")
		}
	}
	return nil
}

// canOpenWatch recognizes only the first stage of a watch. The stream
// parser validates the subsequent event transformations before opening it.
func canOpenWatch(ctx context.Context, db string, doc *types.Document) bool {
	if doc.Command() == "explain" {
		value, _ := doc.Get("explain")
		doc, _ = value.(*types.Document)
	}
	if doc.Len() == 0 || doc.Command() != "aggregate" {
		return false
	}
	raw, _ := doc.Get("pipeline")
	pipeline, _ := raw.(*types.Array)
	if pipeline.Len() == 0 {
		return false
	}
	first, _ := pipeline.Get(0)
	stage, _ := first.(*types.Document)
	if stage.Len() != 1 || stage.Command() != "$changeStream" {
		return false
	}
	value, _ := stage.Get("$changeStream")
	spec, ok := value.(*types.Document)
	if !ok {
		return false
	}
	cluster, _ := spec.Get("allChangesForCluster")
	coll, collectionless, err := common.AggregateCollection(doc)
	return err == nil && canWatch(ctx, db, coll, collectionless, cluster == true)
}

// canWatch uses the same scope for opening, explaining and continuing a
// watch. A namespace filter in the pipeline never narrows this requirement.
func canWatch(ctx context.Context, db, coll string, collectionless, cluster bool) bool {
	if validateChangeStreamNamespace(db, coll, !collectionless, cluster) != nil {
		return false
	}
	if cluster {
		db = ""
	}
	if collectionless {
		coll = ""
	} else if coll == "" || strings.HasPrefix(coll, "$") {
		return false
	}
	return common.HasDatabaseRole(ctx, db, false) ||
		common.HasCollectionAction(ctx, db, coll, "find") && common.HasCollectionAction(ctx, db, coll, "changeStream")
}

// validateChangeStreamNamespace checks the requested watch scope.
func validateChangeStreamNamespace(db, collection string, collectionLevel, cluster bool) error {
	if cluster {
		if db != "admin" || collectionLevel {
			return changeStreamError(handlererrors.ErrInvalidOptions, "allChangesForCluster requires a collectionless aggregate on admin")
		}
		return nil
	}
	if strings.HasPrefix(collection, "system.") || db == "admin" || db == "local" || db == "config" {
		return changeStreamError(handlererrors.ErrInvalidNamespace, "Change streams are unavailable on system namespaces")
	}
	return nil
}

func changeStreamError(code handlererrors.ErrorCode, message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(code, message, "$changeStream")
}

func parseChangeStream(ctx context.Context, pipeline []any) (changeStreamOptions, error) {
	var opts changeStreamOptions
	first := pipeline[0].(*types.Document)
	if first.Len() != 1 {
		return opts, changeStreamError(handlererrors.ErrStageInvalid, "$changeStream requires a single stage field")
	}
	spec, err := common.GetRequiredParam[*types.Document](first, "$changeStream")
	if err != nil {
		return opts, err
	}
	var resumeAfter, startAfter *types.Document
	for _, key := range spec.Keys() {
		switch key {
		case "resumeAfter":
			resumeAfter, err = common.GetRequiredParam[*types.Document](spec, key)
		case "startAfter":
			startAfter, err = common.GetRequiredParam[*types.Document](spec, key)
		case "fullDocument":
			opts.fullDocument, err = common.GetRequiredParam[string](spec, key)
			if err == nil && opts.fullDocument != "default" && opts.fullDocument != "updateLookup" &&
				opts.fullDocument != "whenAvailable" && opts.fullDocument != "required" {
				return opts, changeStreamError(handlererrors.ErrBadValue, fmt.Sprintf("Enumeration value '%s' for field '$changeStream.fullDocument' is not a valid value.", opts.fullDocument))
			}
		case "matchCollectionUUIDForUpdateLookup":
			opts.matchCollectionUUID, err = common.GetRequiredParam[bool](spec, key)
			if err != nil {
				return opts, changeStreamError(handlererrors.ErrTypeMismatch, "matchCollectionUUIDForUpdateLookup must be a boolean")
			}
		case "fullDocumentBeforeChange":
			opts.beforeChange, err = common.GetRequiredParam[string](spec, key)
			if err == nil && opts.beforeChange != "off" && opts.beforeChange != "whenAvailable" && opts.beforeChange != "required" {
				return opts, changeStreamError(handlererrors.ErrBadValue, fmt.Sprintf("Enumeration value '%s' for field '$changeStream.fullDocumentBeforeChange' is not a valid value.", opts.beforeChange))
			}
		case "startAtOperationTime":
			var ts types.Timestamp
			ts, err = common.GetRequiredParam[types.Timestamp](spec, key)
			opts.startAt = &ts
		case "showExpandedEvents":
			opts.showExpandedEvents, err = common.GetRequiredParam[bool](spec, key)
			if err != nil {
				value, _ := spec.Get(key)
				return opts, changeStreamError(handlererrors.ErrTypeMismatch, fmt.Sprintf("Field '%s' should be a boolean value, but found: %s", key, handlerparams.AliasFromType(value)))
			}
		case "allChangesForCluster":
			opts.allChangesForCluster, err = common.GetRequiredParam[bool](spec, key)
			if err != nil {
				return opts, changeStreamError(handlererrors.ErrTypeMismatch, "allChangesForCluster must be a boolean")
			}
		default:
			return opts, changeStreamError(handlererrors.ErrorCode(40415), fmt.Sprintf("BSON field '$changeStream.%s' is an unknown field.", key))
		}
		if err != nil {
			return opts, err
		}
	}
	if resumeAfter != nil && startAfter != nil || opts.startAt != nil && (resumeAfter != nil || startAfter != nil) {
		for _, token := range []*types.Document{resumeAfter, startAfter} {
			if token != nil {
				if _, _, _, _, err := parseChangeToken(token); err != nil {
					return opts, err
				}
			}
		}
		if resumeAfter != nil && startAfter != nil {
			return opts, changeStreamError(handlererrors.ErrorCode(50865), "Do not specify both 'resumeAfter' and 'startAfter' in a $changeStream stage")
		}
		return opts, changeStreamError(handlererrors.ErrorCode(40674), "Only one type of resume option is allowed, but multiple were found")
	}
	opts.resumeToken, opts.startAfter = resumeAfter, startAfter != nil
	if opts.startAfter {
		opts.resumeToken = startAfter
	}
	for _, value := range pipeline[1:] {
		stage, ok := value.(*types.Document)
		if !ok || stage.Len() != 1 {
			return opts, changeStreamError(handlererrors.ErrStageInvalid, "Expected a single-field change stream pipeline stage")
		}
		switch stage.Command() {
		case "$changeStreamSplitLargeEvent":
			opts.splitLargeEvents = true
		case "$match", "$project", "$redact", "$addFields", "$set", "$unset", "$replaceRoot", "$replaceWith":
			parsed, err := stages.NewStageContext(ctx, stage)
			if err != nil {
				return opts, err
			}
			if stage.Command() == "$match" && (opts.fullDocument == "required" || opts.beforeChange == "required") {
				filter := must.NotFail(common.GetRequiredParam[*types.Document](stage, "$match"))
				if early := changeMetadataMatch(filter, opts.pipeline, true); early.Len() != 0 {
					opts.imagePreFilters = append(opts.imagePreFilters, early)
				}
			}
			opts.pipeline = append(opts.pipeline, parsed)
		default:
			return opts, changeStreamError(handlererrors.ErrStageInvalid, fmt.Sprintf("%s is not supported in a change stream pipeline", stage.Command()))
		}
	}
	return opts, nil
}

// changeMetadataMatch extracts predicates that can discard an event without
// loading its required document images. Conjuncts can move independently,
// while a disjunction needs a rewrite for every branch. A NOR can discard
// branches only when the retained rewrites are exact.
func changeMetadataMatch(filter *types.Document, prefix []aggregations.Stage, partial bool) *types.Document {
	result := types.MakeArray(filter.Len())
	for _, key := range filter.Keys() {
		value := must.NotFail(filter.Get(key))
		switch key {
		case "$and", "$or", "$nor":
			clauses, ok := value.(*types.Array)
			if !ok || clauses.Len() == 0 {
				return types.MakeDocument(0)
			}
			allowDiscard := key != "$or" && partial
			partialChild := key != "$nor" && partial
			early := types.MakeArray(clauses.Len())
			for i := 0; i < clauses.Len(); i++ {
				clause, ok := must.NotFail(clauses.Get(i)).(*types.Document)
				if !ok {
					return types.MakeDocument(0)
				}
				part := changeMetadataMatch(clause, prefix, partialChild)
				if part.Len() == 0 && clause.Len() != 0 {
					if !allowDiscard {
						early = nil
						break
					}
					continue
				}
				early.Append(part)
			}
			if early != nil && early.Len() != 0 {
				result.Append(must.NotFail(types.NewDocument(key, early)))
			} else if !partial {
				return types.MakeDocument(0)
			}
		case "$expr":
			if expr := changeMetadataBooleanExpr(value, prefix, partial); expr != nil {
				result.Append(must.NotFail(types.NewDocument("$expr", expr)))
			} else if !partial {
				return types.MakeDocument(0)
			}
		default:
			source, ok := changeMetadataSource(key, prefix, false)
			// A negated predicate can become true when redaction removes a field.
			if !ok && partial {
				if portion := changeMetadataRedactPortion(value); portion != nil {
					source, ok = changeMetadataSource(key, prefix, true)
					value = portion
				}
			}
			if ok {
				result.Append(must.NotFail(types.NewDocument(source, value)))
			} else if !partial {
				return types.MakeDocument(0)
			}
		}
	}
	switch result.Len() {
	case 0:
		return types.MakeDocument(0)
	case 1:
		return must.NotFail(result.Get(0)).(*types.Document)
	default:
		return must.NotFail(types.NewDocument("$and", result))
	}
}

func changeMetadataSource(path string, prefix []aggregations.Stage, redactSafe bool) (string, bool) {
	if strings.HasPrefix(path, "$") {
		return "", false
	}
	for i := len(prefix) - 1; i >= 0; i-- {
		source, ok := stages.MatchSourcePath(prefix[i], path, redactSafe)
		// MongoDB retains the required-image error for a filter through a
		// projected alias of an embedded document key.
		if !ok || (source != path && strings.HasPrefix(source, "documentKey._id.")) {
			return "", false
		}
		path = source
	}
	switch path {
	case "_id", "_id._data", "operationType", "ns", "ns.db", "ns.coll", "documentKey", "documentKey._id",
		"clusterTime", "wallTime", "collectionUUID", "updateDescription":
		return path, true
	default:
		return path, strings.HasPrefix(path, "updateDescription.") || strings.HasPrefix(path, "documentKey._id.")
	}
}

// changeMetadataValue rewrites a complete deterministic expression. An
// image-dependent operand prevents moving the enclosing expression, even
// inside an array, a named argument or an unselected conditional branch.
func changeMetadataValue(value any, prefix []aggregations.Stage) any {
	return changeScopedMetadata(value, prefix, nil)
}

func changeScopedMetadata(value any, prefix []aggregations.Stage, scope map[string]bool) any {
	switch v := value.(type) {
	case string:
		if !strings.HasPrefix(v, "$") {
			return v
		}
		if variable, ok := strings.CutPrefix(v, "$$"); ok {
			name, _, _ := strings.Cut(variable, ".")
			if scope[name] {
				return v
			}
		}
		ref := strings.TrimPrefix(v, "$")
		for _, root := range []string{"$$ROOT.", "$$CURRENT."} {
			if suffix, ok := strings.CutPrefix(v, root); ok {
				ref = suffix
				break
			}
		}
		if path, ok := changeMetadataSource(ref, prefix, false); ok {
			return "$" + path
		}
	case *types.Array:
		out := types.MakeArray(v.Len())
		for i := range v.Len() {
			item := changeScopedMetadata(must.NotFail(v.Get(i)), prefix, scope)
			if item == nil {
				return nil
			}
			out.Append(item)
		}
		return out
	case *types.Document:
		if v.Len() == 1 && (v.Has("$literal") || v.Has("$const")) {
			return v
		}
		if v.Len() == 1 {
			switch v.Command() {
			case "$let", "$map", "$filter", "$reduce":
				return changeMetadataBinding(v, prefix, scope)
			}
		}
		out := types.MakeDocument(v.Len())
		for _, key := range v.Keys() {
			if strings.HasPrefix(key, "$") {
				switch key {
				case "$year", "$month", "$dayOfMonth", "$dayOfWeek", "$dayOfYear", "$hour", "$minute", "$second", "$millisecond",
					"$week", "$isoWeek", "$isoWeekYear", "$isoDayOfWeek", "$dateToString", "$dateDiff", "$dateAdd", "$dateSubtract", "$dateTrunc", "$dateToParts",
					"$and", "$or", "$not", "$eq", "$ne", "$lt", "$lte", "$gt", "$gte", "$cmp", "$in",
					"$cond", "$ifNull", "$switch", "$type", "$isArray", "$isNumber", "$size", "$arrayElemAt",
					"$concat", "$strLenBytes", "$strLenCP", "$toUpper", "$toLower", "$regexMatch", "$regexFind", "$regexFindAll",
					"$abs", "$add", "$subtract", "$multiply", "$divide", "$mod", "$toString", "$toBool":
				default:
					return nil
				}
			}
			item := changeScopedMetadata(must.NotFail(v.Get(key)), prefix, scope)
			if item == nil {
				return nil
			}
			out.Set(key, item)
		}
		return out
	default:
		// BSON null has its own type. Go nil signals an unsafe rewrite.
		return value
	}
	return nil
}

// Declarations, inputs and initial values are evaluated outside the body.
// A rebound CURRENT would also change the meaning of ordinary field paths.
func changeMetadataBinding(expr *types.Document, prefix []aggregations.Stage, outer map[string]bool) any {
	name := expr.Command()
	spec, ok := must.NotFail(expr.Get(name)).(*types.Document)
	if !ok {
		return nil
	}
	var local map[string]bool
	if name == "$let" {
		raw, _ := spec.Get("vars")
		vars, ok := raw.(*types.Document)
		if !ok {
			return nil
		}
		local = make(map[string]bool, len(outer)+vars.Len())
		maps.Copy(local, outer)
		for _, k := range vars.Keys() {
			local[k] = true
		}
	} else {
		var err error
		local, err = operators.ArrayExpressionScope(expr, outer)
		if err != nil {
			return nil
		}
	}
	if local["CURRENT"] || local["ROOT"] {
		return nil
	}
	out := types.MakeDocument(spec.Len())
	for _, k := range spec.Keys() {
		scope := outer
		if k == "in" || k == "cond" {
			scope = local
		}
		item := changeScopedMetadata(must.NotFail(spec.Get(k)), prefix, scope)
		if item == nil {
			return nil
		}
		out.Set(k, item)
	}
	return must.NotFail(types.NewDocument(name, out))
}

func changeMetadataBooleanExpr(value any, prefix []aggregations.Stage, partial bool) any {
	if moved := changeMetadataValue(value, prefix); moved != nil {
		return moved
	}
	if partial {
		if expr := changeMetadataExpr(value, prefix, true); expr != nil {
			return expr
		}
	}
	return nil
}

// Only operator documents participate in partial logical extraction.
// Bare field predicates may move when the whole expression is independent.
func changeMetadataExpr(value any, prefix []aggregations.Stage, partial bool) *types.Document {
	expr, ok := value.(*types.Document)
	if !ok || expr.Len() != 1 {
		return nil
	}
	if moved, ok := changeMetadataValue(expr, prefix).(*types.Document); ok {
		return moved
	}
	if !partial {
		return nil
	}
	name := expr.Command()
	operands, ok := must.NotFail(expr.Get(name)).(*types.Array)
	if !ok || operands.Len() == 0 {
		return nil
	}
	var out *types.Array
	switch name {
	case "$and", "$or":
		out = changeMetadataExprBranches(operands, prefix, name == "$and", true)
	case "$not":
		if operands.Len() != 1 {
			return nil
		}
		child, ok := must.NotFail(operands.Get(0)).(*types.Document)
		if !ok || child.Len() != 1 || !child.Has("$or") {
			return nil
		}
		branches, ok := must.NotFail(child.Get("$or")).(*types.Array)
		if !ok {
			return nil
		}
		moved := changeMetadataExprBranches(branches, prefix, true, false)
		if moved.Len() == 0 {
			return nil
		}
		out = must.NotFail(types.NewArray(must.NotFail(types.NewDocument("$or", moved))))
	}
	if out.Len() == 0 {
		return nil
	}
	return must.NotFail(types.NewDocument(name, out))
}

func changeMetadataExprBranches(operands *types.Array, prefix []aggregations.Stage, allowDiscard, partialChild bool) *types.Array {
	out := types.MakeArray(operands.Len())
	for i := range operands.Len() {
		child := changeMetadataExpr(must.NotFail(operands.Get(i)), prefix, partialChild)
		if child != nil {
			out.Append(child)
		} else if !allowDiscard {
			return nil
		}
	}
	return out
}

// changeMetadataRedactPortion returns conditions that must already match
// before redaction.
func changeMetadataRedactPortion(value any) any {
	condition, ok := value.(*types.Document)
	if !ok {
		if changeMetadataRedactScalar(value) {
			return value
		}
		return nil
	}
	safe := types.MakeDocument(condition.Len())
	for _, op := range condition.Keys() {
		operand := must.NotFail(condition.Get(op))
		if safeOperand := changeMetadataRedactOperand(op, operand); safeOperand != nil {
			safe.Set(op, safeOperand)
		}
	}
	if safe.Len() == 0 {
		return nil
	}
	return safe
}

func changeMetadataRedactOperand(op string, operand any) any {
	switch op {
	case "$type", "$regex", "$options", "$mod", "$bitsAllClear", "$bitsAllSet", "$bitsAnyClear", "$bitsAnySet":
		// The match parser has already validated these operators.
		return operand
	case "$eq", "$lt", "$lte", "$gt", "$gte":
		if changeMetadataRedactScalar(operand) {
			return operand
		}
	case "$in", "$all":
		values, ok := operand.(*types.Array)
		if !ok {
			return nil
		}
		safe := types.MakeArray(values.Len())
		for i := range values.Len() {
			value := must.NotFail(values.Get(i))
			switch {
			case changeMetadataRedactScalar(value):
				safe.Append(value)
			case op == "$in":
				return nil
			}
		}
		if op == "$in" || safe.Len() > 0 {
			return safe
		}
	case "$elemMatch":
		query, ok := operand.(*types.Document)
		if !ok || query.Len() == 0 {
			return nil
		}
		if strings.HasPrefix(query.Command(), "$") {
			return changeMetadataRedactPortion(query)
		}
		if safe := changeMetadataRedactQuery(query); safe.Len() > 0 {
			return safe
		}
	}
	return nil
}

// changeMetadataRedactQuery extracts necessary conditions on a single element.
func changeMetadataRedactQuery(query *types.Document) *types.Document {
	safe := types.MakeDocument(query.Len())
	for _, field := range query.Keys() {
		value := must.NotFail(query.Get(field))
		switch {
		case field == "$and" || field == "$or":
			clauses, ok := value.(*types.Array)
			if !ok {
				continue
			}
			parts := types.MakeArray(clauses.Len())
			for i := range clauses.Len() {
				clause, ok := must.NotFail(clauses.Get(i)).(*types.Document)
				if !ok {
					return types.MakeDocument(0)
				}
				part := changeMetadataRedactQuery(clause)
				if part.Len() > 0 {
					parts.Append(part)
				}
			}
			if parts.Len() > 0 && (field == "$and" || parts.Len() == clauses.Len()) {
				safe.Set(field, parts)
			}
		case !strings.HasPrefix(field, "$") && stages.RedactSafeMatchPath(field):
			if portion := changeMetadataRedactPortion(value); portion != nil {
				safe.Set(field, portion)
			}
		}
	}
	return safe
}

func changeMetadataRedactScalar(value any) bool {
	_, regex := value.(types.Regex)
	return regex || changeMetadataScalar(value)
}

func changeMetadataScalar(value any) bool {
	switch value.(type) {
	case string, int32, int64, float64, types.Decimal128, bool, types.Binary, types.ObjectID, types.Timestamp, time.Time:
		return true
	default:
		return false
	}
}

func (h *Handler) openChangeStream(connCtx, readCtx context.Context, db, name string, owner conninfo.Principal,
	database backends.Database, collection backends.Collection, opts changeStreamOptions, batchSize int64, cursorSession *session.CursorSession,
) (*wire.OpMsg, error) {
	stream, err := h.prepareChangeStream(readCtx, db, name, database, collection, opts)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(connCtx)
	stream.ctx = ctx
	batch, err := stream.readBatch(readCtx, batchSize, 0)
	if err != nil {
		cancel()
		return nil, err
	}
	profileJournalRead(connCtx, batch.recordsExamined)
	if batch.exhausted {
		cancel()
		return h.changeStreamReply(0, db+"."+name, "firstBatch", batch)
	}
	empty := iterator.Values(iterator.ForSlice([]*types.Document(nil)))
	c := h.cursors.NewCursor(ctx, iterator.WithClose(empty, func() { empty.Close(); cancel() }), &cursor.NewParams{
		Owner:   owner,
		Origin:  "aggregate",
		Cancel:  retainOperation(ctx),
		Session: cursorSession,
		DB:      db, Collection: name, Type: cursor.Normal, Data: stream,
	})
	response, err := h.changeStreamReply(c.ID, db+"."+name, "firstBatch", batch)
	if err != nil {
		c.Close()
	}
	if err == nil {
		c.RecordBatch(batch.documents.Len())
	}

	return response, err
}

// prepareChangeStream resolves the journal and starting position without registering a cursor.
func (h *Handler) prepareChangeStream(readCtx context.Context, db, name string, database backends.Database, collection backends.Collection, opts changeStreamOptions) (*changeStreamCursor, error) {
	var journal backends.ChangeJournal
	var archive backends.ChangeJournalArchive
	var err error
	var id string
	var position int64
	var fragment int
	if opts.resumeToken != nil {
		id, position, opts.startAt, fragment, err = parseChangeToken(opts.resumeToken)
		if err != nil {
			return nil, err
		}
	}
	switch {
	case opts.allChangesForCluster:
		source, ok := database.(backends.DeploymentChangeJournal)
		if !ok {
			return nil, changeStreamError(handlererrors.ErrNotImplemented, "The storage backend does not support deployment change streams")
		}
		journal, err = source.OpenDeploymentChangeJournal(readCtx)
	case collection == nil:
		archive, _ = database.(backends.ChangeJournalArchive)
		source, ok := database.(backends.ChangeJournalDatabase)
		if !ok {
			return nil, changeStreamError(handlererrors.ErrNotImplemented, "The storage backend does not support database change streams")
		}
		journal, err = source.OpenDatabaseChangeJournal(readCtx)
		if errors.Is(err, backends.ErrChangeJournalUnsupported) {
			return nil, changeStreamError(handlererrors.ErrNotImplemented, "The storage backend does not support database change streams")
		}
	default:
		archive, _ = collection.(backends.ChangeJournalArchive)
		source, ok := collection.(backends.ChangeJournalCollection)
		if !ok {
			return nil, changeStreamError(handlererrors.ErrNotImplemented, "The storage backend does not support native change streams")
		}
		journal, err = source.OpenChangeJournal(readCtx)
	}
	if errors.Is(err, backends.ErrChangeJournalUnsupported) {
		return nil, changeStreamError(handlererrors.ErrNotImplemented, "The storage backend does not support native change streams")
	}
	if err != nil {
		return nil, err
	}
	if journal == nil {
		if opts.resumeToken != nil {
			return nil, changeStreamError(handlererrors.ErrChangeStreamHistoryLost, "The watched collection no longer exists")
		}
		return nil, changeStreamError(handlererrors.ErrNamespaceNotFound, "Change streams require an existing collection")
	}
	if opts.resumeToken == nil {
		position = journal.Position()
	}
	if opts.resumeToken != nil {
		active := journal
		var successor string
		if id != active.CollectionID() {
			if archive != nil {
				journal, successor, err = archive.OpenArchivedChangeJournal(readCtx, id)
				if err != nil {
					return nil, err
				}
			} else {
				journal = nil
			}
			if journal == nil {
				return nil, changeStreamError(handlererrors.ErrChangeStreamHistoryLost, "Resume token belongs to a different collection incarnation")
			}
		}
		if position > journal.Position() {
			return nil, changeStreamError(handlererrors.ErrBadValue, "Resume token is ahead of the change journal")
		}
		if successor != "" && position == journal.Position() && fragment == 0 {
			if !opts.startAfter {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidResumeToken,
					"Attempting to resume a change stream using 'resumeAfter' is not allowed from an invalidate notification")
			}
			journal = active
			if active.CollectionID() != successor {
				journal, _, err = archive.OpenArchivedChangeJournal(readCtx, successor)
				if err != nil {
					return nil, err
				}
				if journal == nil {
					return nil, changeStreamError(handlererrors.ErrChangeStreamHistoryLost, "The collection history after invalidate is no longer retained")
				}
			}
			position, opts.startAt = 0, nil
		}
		if fragment != 0 {
			if !opts.splitLargeEvents {
				return nil, changeStreamError(handlererrors.ErrBadValue, "A fragment resume token requires $changeStreamSplitLargeEvent")
			}
			position--
		}
		page, err := journal.Read(readCtx, position, 1)
		if err != nil {
			return nil, err
		}
		if err = checkChangePosition(page.Earliest, position); err != nil {
			return nil, err
		}
		if fragment != 0 && (len(page.Records) == 0 || page.Records[0].Sequence != position+1) {
			return nil, changeStreamError(handlererrors.ErrChangeStreamHistoryLost, "The fragmented event is no longer retained")
		}
	} else if opts.startAt != nil {
		page, err := journal.Read(readCtx, 0, 1)
		if err != nil {
			return nil, err
		}
		position = max(0, page.Earliest-1)
		if page.Earliest > 1 && *opts.startAt < changeClusterTime(page.Records[0]) {
			return nil, changeStreamError(handlererrors.ErrChangeStreamHistoryLost, "The start time precedes the retained change history")
		}
	}

	return &changeStreamCursor{
		backend: h.b, ctx: readCtx, journal: journal, collection: collection, database: database, options: opts, position: position, fragment: fragment,
		namespace: must.NotFail(types.NewDocument("db", db, "coll", name)),
	}, nil
}

func parseChangeToken(token *types.Document) (string, int64, *types.Timestamp, int, error) {
	data, err := common.GetRequiredParam[string](token, "_data")
	if err != nil {
		return "", 0, nil, 0, changeStreamError(handlererrors.ErrResumeTokenDataType, "Resume token _data must be a string")
	}
	if data == "" {
		return "", 0, nil, 0, changeStreamError(handlererrors.ErrResumeTokenEmpty, "Invalid empty resume token")
	}
	positionData, suffix, hasFragment := strings.Cut(data, "#")
	id, value, ok := strings.Cut(positionData, ":")
	seq, cutoff, hasCutoff := strings.Cut(value, ":")
	position, err := strconv.ParseInt(seq, 10, 64)
	if !ok || err != nil || id == "" || position < 0 || token.Len() != 1 {
		return "", 0, nil, 0, changeStreamError(handlererrors.ErrFailedToParse, "Malformed change stream resume token")
	}
	var fragment int
	if hasFragment {
		index, layout, ok := strings.Cut(suffix, ".")
		fragment, err = strconv.Atoi(index)
		_, layoutErr := strconv.ParseUint(layout, 16, 64)
		if !ok || err != nil || fragment <= 0 || position == 0 || len(layout) != 16 || layoutErr != nil {
			return "", 0, nil, 0, changeStreamError(handlererrors.ErrFailedToParse, "Malformed change stream fragment token")
		}
	}
	if !hasCutoff {
		return id, position, nil, fragment, nil
	}
	raw, err := strconv.ParseUint(cutoff, 10, 64)
	if err != nil {
		return "", 0, nil, 0, changeStreamError(handlererrors.ErrFailedToParse, "Malformed change stream resume token")
	}
	startAt := types.Timestamp(raw)
	return id, position, &startAt, fragment, nil
}

func (c *changeStreamCursor) token(position int64) *types.Document {
	return c.fragmentToken(position, 0, "")
}

func (c *changeStreamCursor) fragmentToken(position int64, fragment int, layout string) *types.Document {
	data := c.journal.CollectionID() + ":" + strconv.FormatInt(position, 10)
	if c.options.startAt != nil {
		data += ":" + strconv.FormatUint(uint64(*c.options.startAt), 10)
	}
	if fragment != 0 {
		data += "#" + strconv.Itoa(fragment) + "." + layout
	}
	return must.NotFail(types.NewDocument("_data", data))
}

func changeClusterTime(record backends.ChangeRecord) types.Timestamp {
	if record.ClusterTime != 0 {
		return record.ClusterTime
	}
	// Carry the high sequence bits into the seconds component so the encoded
	// timestamp continues to increase if the journal wraps the BSON increment.
	carry := time.Duration(record.Sequence>>32) * time.Second
	return types.NewTimestamp(record.WallTime.Add(carry), uint32(record.Sequence))
}

func checkChangePosition(earliest, position int64) error {
	if earliest > 0 && position < earliest-1 {
		return changeStreamError(handlererrors.ErrChangeStreamHistoryLost, "The resume position precedes the retained change history")
	}
	return nil
}

func (h *Handler) changeStreamReply(id int64, ns, batchField string, batch changeBatch) (*wire.OpMsg, error) {
	cur := must.NotFail(types.NewDocument("id", id, "ns", ns, batchField, batch.documents, "postBatchResumeToken", batch.token))
	reply := must.NotFail(types.NewDocument("cursor", cur, "ok", float64(1)))
	if batch.operationTime != 0 {
		h.observeJournalTime(batch.operationTime)
		reply.Set("operationTime", batch.operationTime)
	}
	return documentOpMsg(reply)
}

func (c *changeStreamCursor) readBatch(requestCtx context.Context, batchSize int64, await time.Duration) (changeBatch, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// getMore supplies a fresh request deadline, but comparisons belong to the watch.
	requestCtx = aggregations.WithCollation(requestCtx, aggregations.ReadCollation(c.ctx))
	ctx, cancel := context.WithCancel(requestCtx)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	if err := c.ctx.Err(); err != nil {
		return changeBatch{}, err
	}

	if c.exhausted {
		return changeBatch{documents: types.MakeArray(0), token: c.token(c.position), operationTime: c.operationTime, exhausted: true}, nil
	}

	size := 0
	batch := types.MakeArray(0)
	position, fragment, pending := c.position, c.fragment, c.pending
	operationTime := c.operationTime
	deadline := time.Now().Add(await)
	var readyThrough, recordsExamined int64
	for int64(batch.Len()) < batchSize {
		if c.readThrough != nil && position >= *c.readThrough {
			break
		}
		if err := ctx.Err(); err != nil {
			return changeBatch{}, err
		}
		limit := 64
		if c.readThrough != nil {
			limit = int(min(int64(limit), *c.readThrough-position))
		}
		page, err := c.journal.Read(ctx, position, limit)
		if errors.Is(err, backends.ErrChangeJournalInvalidated) {
			return changeBatch{}, changeStreamError(handlererrors.ErrChangeStreamHistoryLost, "The watched collection was dropped or renamed")
		}
		if err != nil {
			return changeBatch{}, err
		}
		if err = checkChangePosition(page.Earliest, position); err != nil {
			return changeBatch{}, err
		}
		full := false
		for _, record := range page.Records {
			if c.readThrough != nil && record.Sequence > *c.readThrough {
				full = true
				break
			}
			recordsExamined++
			timestamp := changeClusterTime(record)
			if c.options.startAt != nil && timestamp < *c.options.startAt {
				if fragment != 0 {
					return changeBatch{}, changeStreamError(handlererrors.ErrBadValue, "Fragment token timestamp is after its change event")
				}
				position = record.Sequence
				operationTime = timestamp
				if record.Operation == "invalidate" {
					c.exhausted = true
					break
				}
				continue
			}
			events := pending
			if events == nil {
				events, err = c.sizedEvents(ctx, record)
				if err != nil {
					return changeBatch{}, err
				}
				if fragment != 0 {
					if fragment >= len(events) {
						return changeBatch{}, changeStreamError(handlererrors.ErrChangeStreamHistoryLost, "The change stream fragment can no longer be reconstructed")
					}
					token, _ := events[fragment-1].doc.Get("_id")
					if !types.Identical(token, c.options.resumeToken) {
						return changeBatch{}, changeStreamError(handlererrors.ErrChangeStreamHistoryLost, "The fragmented change event layout has changed")
					}
				}
			}
			for fragment < len(events) {
				event := events[fragment]
				eventSize := event.size + len(strconv.Itoa(batch.Len())) + 2
				if int64(batch.Len()) >= batchSize || size+eventSize > maxChangeBatchBytes {
					full = true
					break
				}
				size += eventSize
				if batch.Len() == 0 {
					readyThrough = page.Latest
				}
				batch.Append(event.doc)
				if c.splitStats != nil {
					c.splitStats.Returned++
				}
				operationTime = timestamp
				fragment++
			}
			if full {
				if fragment != 0 {
					position = record.Sequence - 1
					pending = events
				}
				break
			}
			fragment, pending = 0, nil
			position = record.Sequence
			operationTime = timestamp
			if record.Operation == "invalidate" {
				c.exhausted = true
				break
			}
			if int64(batch.Len()) >= batchSize {
				full = true
				break
			}
		}
		if c.exhausted || full || (position >= page.Latest && batch.Len() != 0) {
			break
		}
		remaining := time.Until(deadline)
		// Once a result is available, drain the backlog that was visible
		// with it. Bound this by that snapshot so continued writes cannot
		// keep getMore busy forever after the await window expires.
		if await > 0 && remaining <= 0 && (batch.Len() == 0 || position >= readyThrough) {
			break
		}
		if position < page.Latest {
			continue
		}
		if remaining <= 0 {
			break
		}
		timer := time.NewTimer(min(remaining, 25*time.Millisecond))
		select {
		case <-ctx.Done():
			timer.Stop()
			return changeBatch{}, ctx.Err()
		case <-timer.C:
		}
	}
	c.position, c.fragment, c.pending = position, fragment, pending
	c.operationTime = operationTime
	result := changeBatch{recordsExamined: recordsExamined, documents: batch, operationTime: operationTime, exhausted: c.exhausted}
	switch {
	case fragment == 0:
		result.token = c.token(position)
	case pending == nil:
		result.token = c.options.resumeToken
	default:
		token, _ := pending[fragment-1].doc.Get("_id")
		result.token = token.(*types.Document)
	}
	return result, nil
}

func (c *changeStreamCursor) event(ctx context.Context, record backends.ChangeRecord) (*types.Document, error) {
	var sourceStart time.Time
	if c.sourceStats != nil {
		sourceStart = time.Now()
		defer func() {
			if !sourceStart.IsZero() {
				c.sourceStats.Elapsed += time.Since(sourceStart)
			}
		}()
	}

	if !c.options.showExpandedEvents {
		switch record.Operation {
		case "create", "createIndexes", "dropIndexes", "modify":
			return nil, nil
		}
	}
	namespace := c.namespace.DeepCopy()
	if record.Database != "" {
		namespace.Set("db", record.Database)
	}
	if record.Collection != "" {
		namespace.Set("coll", record.Collection)
	}
	event := must.NotFail(types.NewDocument(
		"_id", c.token(record.Sequence), "operationType", record.Operation,
		"clusterTime", changeClusterTime(record),
		"wallTime", record.WallTime, "ns", namespace,
	))
	switch record.Operation {
	case "invalidate":
		event.Remove("ns")
	case "dropDatabase":
		namespace.Remove("coll")
	case "create", "drop", "rename", "createIndexes", "dropIndexes", "modify":
		if record.Operation == "rename" {
			if source, err := record.After.Get("ns"); err == nil {
				event.Set("ns", source)
			}
		}
		if record.Operation == "create" {
			event.Set("nsType", "collection")
		}
		for _, field := range []string{"to", "operationDescription", "collectionUUID", "stateBeforeChange"} {
			if field != "to" && !c.options.showExpandedEvents {
				continue
			}
			if value, err := record.After.Get(field); err == nil {
				event.Set(field, value)
			}
		}
	default:
		if c.options.showExpandedEvents && len(record.CollectionUUID.B) != 0 {
			event.Set("collectionUUID", record.CollectionUUID)
		}
		if err := c.addDocumentChangeFields(ctx, event, record); err != nil {
			var commandErr *handlererrors.CommandError
			if errors.As(err, &commandErr) && commandErr.Code() == handlererrors.ErrNoMatchingDocument {
				for _, filter := range c.options.imagePreFilters {
					matches, filterErr := common.FilterDocumentContext(ctx, event, filter)
					if filterErr != nil {
						return nil, filterErr
					}
					if !matches {
						return nil, nil
					}
				}
			}
			return nil, err
		}
	}

	if c.sourceStats != nil {
		c.sourceStats.Returned++
		c.sourceStats.Elapsed += time.Since(sourceStart)
		sourceStart = time.Time{}
	}
	closer := iterator.NewMultiCloser()
	defer closer.Close()
	iter := iterator.Values(iterator.ForSlice([]*types.Document{event}))
	closer.Add(iter)
	iter, err := aggregations.ProcessPipelineWithStats(ctx, iter, closer, c.options.pipeline, c.stageStats)
	if err != nil {
		return nil, err
	}
	_, event, err = iter.Next()
	if errors.Is(err, iterator.ErrIteratorDone) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	value, err := event.Get("_id")
	if err != nil || !types.Identical(value, c.token(record.Sequence)) {
		return nil, changeStreamError(handlererrors.ErrChangeStreamFatal, "A change stream pipeline must preserve the resume token")
	}
	return event, nil
}

func (c *changeStreamCursor) addDocumentChangeFields(ctx context.Context, event *types.Document, record backends.ChangeRecord) error {
	// The document key addresses the document as it existed before the write.
	// A replacement can change the BSON encoding of a numerically equal _id.
	keyImage := record.Before
	if keyImage == nil {
		keyImage = record.After
	}
	id, err := keyImage.Get("_id")
	if err != nil {
		return err
	}
	event.Set("documentKey", must.NotFail(types.NewDocument("_id", id)))
	var description *types.Document
	if record.Operation == "update" && record.UpdatePaths.Pipeline {
		description, err = describePipelineUpdate(record.Before, record.After, c.options.showExpandedEvents)
		if err != nil {
			return err
		}
		if description == nil {
			record.Operation = "replace"
			event.Set("operationType", record.Operation)
		}
	}
	switch record.Operation {
	case "insert", "replace":
		event.Set("fullDocument", record.After)
	case "update":
		if description == nil {
			description = describeChangeUpdate(record.Before, record.After, c.options.showExpandedEvents, record.UpdatePaths)
		}
		event.Set("updateDescription", description)
		switch c.options.fullDocument {
		case "whenAvailable", "required":
			if err := setChangeStreamImage(event, "fullDocument", c.options.fullDocument, record.After, record.ImagesDisabled); err != nil {
				return err
			}
		case "updateLookup":
			current, err := c.lookupDocument(ctx, record, id)
			if err != nil {
				return err
			}
			if current == nil {
				event.Set("fullDocument", types.Null)
			} else {
				event.Set("fullDocument", current)
			}
		}
	}
	if record.Before != nil && (c.options.beforeChange == "whenAvailable" || c.options.beforeChange == "required") {
		return setChangeStreamImage(event, "fullDocumentBeforeChange", c.options.beforeChange, record.Before, record.ImagesDisabled)
	}

	return nil
}

func setChangeStreamImage(event *types.Document, field, mode string, image *types.Document, disabled bool) error {
	if !disabled {
		event.Set(field, image)
		return nil
	}
	if mode == "required" {
		return changeStreamError(handlererrors.ErrNoMatchingDocument, "Required change stream image is unavailable: "+field)
	}
	event.Set(field, types.Null)
	return nil
}

func (c *changeStreamCursor) lookupDocument(ctx context.Context, record backends.ChangeRecord, id any) (*types.Document, error) {
	var collectionUUID string
	if c.options.matchCollectionUUID {
		identity, err := uuid.FromBytes(record.CollectionUUID.B)
		if err != nil {
			// Old journal records predate collection UUID recording.
			return nil, nil
		}
		collectionUUID = identity.String()
	}
	filter := must.NotFail(types.NewDocument("_id", must.NotFail(types.NewDocument("$eq", id))))
	collection := c.collection
	if collection == nil {
		var err error
		db := c.database
		if record.Database != "" {
			db, err = c.backend.Database(record.Database)
			if err != nil {
				return nil, err
			}
		}
		collection, err = db.Collection(record.Collection)
		if err != nil {
			return nil, err
		}
	}
	result, err := collection.Query(ctx, &backends.QueryParams{Operation: "aggregate", Filter: filter, MatchCollectionUUID: collectionUUID})
	if err != nil {
		return nil, err
	}
	defer result.Iter.Close()

	for {
		_, doc, err := result.Iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		match, err := common.FilterDocument(doc, filter)
		if err != nil {
			return nil, err
		}
		if match {
			return doc, nil
		}
	}
}
