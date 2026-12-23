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
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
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

// MsgFind implements `find` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgFind(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	document, err := opMsgDocument(msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	params, err := h.parseFindParams(connCtx, document)
	if err != nil {
		return nil, err
	}

	cursorSession, err := h.sessions.OpenCursorSession(connCtx, document)
	if err != nil {
		return nil, err
	}
	defer watchOperationSession(connCtx, cursorSession.Context())()

	owner := cursorOwner(connCtx)

	db, err := h.b.Database(params.DB)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			msg := fmt.Sprintf("Invalid namespace specified '%s.%s'", params.DB, params.Collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "find")
		}

		return nil, lazyerrors.Error(err)
	}

	coll, err := db.Collection(params.Collection)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
			msg := fmt.Sprintf("Invalid collection name: %s", params.Collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "find")
		}

		return nil, lazyerrors.Error(err)
	}

	textIndex, err := common.LoadTextIndex(connCtx, coll, params.Filter)
	if err != nil {
		return nil, err
	}

	connCtx = common.WithTextIndex(connCtx, textIndex)

	var cList *backends.ListCollectionsResult
	collectionParam := backends.ListCollectionsParams{Name: params.Collection}

	if cList, err = db.ListCollections(connCtx, &collectionParam); err != nil {
		return nil, err
	}

	var cInfo backends.CollectionInfo

	if len(cList.Collections) > 0 {
		cInfo = cList.Collections[0]
	}

	capped := cInfo.Capped()
	if params.Tailable {
		if !capped {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				"tailable cursor requested on non capped collection",
				"tailable",
			)
		}
	}

	params.PointLookupSort = cInfo.TimeSeries == nil && !cInfo.TimeSeriesBucket && permitsPointLookupSort(document, params)
	near, filter, err := stages.PlanFindGeoNear(geoFindContext(connCtx, params), coll, params)
	if err != nil {
		return nil, err
	}
	projectionLocale := func(index *types.Document) (func(any) any, bool, error) {
		spec, _ := params.Collation.(*types.Document)
		if index.Len() == 0 {
			return nil, spec == nil, nil
		}
		transform, err := readComparisonKey(index)
		return transform, indexCollationsEqual(index, spec), err
	}
	var lookup *common.IndexProjection
	if near == nil && params.Collation == nil && cInfo.IndexBounds && cInfo.Name != "" {
		lookup, err = common.PlanIndexProjection(connCtx, coll, params, projectionLocale)
		if err != nil {
			return nil, indexHintError(err)
		}
	}
	qp, err := h.makeFindQueryParams(connCtx, params, &cInfo)
	if err != nil {
		return nil, err
	}

	if err := h.planFindIndex(connCtx, coll, qp, params, &cInfo); err != nil {
		return nil, err
	}
	// A locale scan has already selected its index. Project that exact scan,
	// without asking the binary planner to select a different index.
	if near == nil && params.Collation != nil && qp.IndexHint != nil && cInfo.IndexBounds {
		project := *params
		project.Hint = qp.IndexHint
		lookup, err = common.PlanIndexProjection(connCtx, coll, &project, projectionLocale)
		if err != nil {
			return nil, indexHintError(err)
		}
	}
	if lookup != nil {
		qp.DecodeFields = nil
	}
	if near != nil {
		qp = &backends.QueryParams{Operation: "find", Comment: qp.Comment}
		params.Filter = filter
		params.PointLookupSort = false
	}

	var notifier oplogNotifier
	var notification <-chan struct{}
	if params.AwaitData {
		if n, ok := h.b.(oplogNotifier); ok {
			notifier = n
			notification = n.Notifications()
		}
	}

	lifetime := session.TransactionLifetime(connCtx)
	if lifetime != nil && (params.Tailable || params.AwaitData) {
		return nil, unsupportedTransaction("Tailable cursors are unsupported in a transaction")
	}

	closer := iterator.NewMultiCloser()
	executionCtx, cancelCursor, stopRequest := transactionCursorExecution(connCtx, closer)
	defer stopRequest()
	ctx, budget := cursor.NewTimeBudget(executionCtx, cursorExecutionLimit(connCtx, params.MaxTimeMS))
	defer budget.Start()()
	if budget != nil {
		closer.Add(budget)
	}
	if lookup != nil {
		ctx = common.WithIndexProjection(ctx, lookup)
	}
	var candidates, examined *int64
	reads := measureProfileRead(connCtx)
	if reads != nil {
		candidates = new(int64)
		examined = &reads.candidates
		qp.PlanStats = &reads.plan
	}
	queryRes, err := common.QueryIndexProjection(ctx, coll, qp, lookup, closer)
	// Tailable cursors retain qp for later polls. The plan belongs only to find.
	qp.PlanStats = nil
	if err != nil {
		closer.Close()
		return nil, handleMaxTimeMSError(indexHintError(err), params.MaxTimeMS, "find")
	}

	var findKeys *cursor.KeyCount
	var measuredKeys *cursor.KeyCount
	if reads != nil && lookup != nil && near == nil && !params.Tailable {
		keys := &cursor.KeyCount{Known: true}
		if lookup.MeasureUnionKeys(func(n int, err error) {
			if err != nil {
				keys.Known = false
				return
			}
			keys.Value += int64(n)
		}) {
			findKeys = keys
			measuredKeys = &connCtx.Value(profileReadKey{}).(*profileRead).batchKeys
		}
	}
	if reads != nil && !params.Tailable && lookup.SingleScan() && near == nil && reads.plan.Summary != "" {
		measured := *params
		if qp.Min.Len() != 0 || qp.Max.Len() != 0 {
			// Count every key in the explicit interval, before makeFindIter
			// evaluates the original predicate.
			measured.Filter = qp.Filter
		} else if reads.plan.LookupFilter != nil {
			measured.Filter = reads.plan.LookupFilter
		}
		if count := profilePlanCounter(&measured, &reads.plan); count != nil {
			findKeys = &cursor.KeyCount{Known: true}
			measuredKeys = &connCtx.Value(profileReadKey{}).(*profileRead).batchKeys
			source := queryRes.Iter
			queryRes.Iter = iterator.ForFunc(func() (struct{}, *types.Document, error) {
				key, doc, err := source.Next()
				if err == nil && findKeys.Known {
					n, countErr := count(ctx, doc)
					if countErr != nil {
						findKeys.Known = false
					} else {
						findKeys.Value += int64(n)
					}
				}
				return key, doc, err
			})
			closer.Add(source)
		}
	}
	iter, err := h.makeFindIterWithStage(ctx, iterator.WithCount(queryRes.Iter, candidates), closer, params, queryRes.Ordered, near)
	if err != nil {
		return nil, handleMaxTimeMSError(indexHintError(err), params.MaxTimeMS, "find")
	}

	t := cursor.Normal

	if params.Tailable {
		t = cursor.Tailable
	}

	if params.AwaitData {
		t = cursor.TailableAwait
	}

	var cursorBudget *cursor.TimeBudget
	if t == cursor.Normal {
		cursorBudget = budget
	}
	if lifetime == nil {
		cancelCursor = retainOperation(ctx)
	}
	var summary string
	var indexes []string
	if reads != nil {
		summary = reads.plan.Summary
		if len(reads.plan.IndexesUsed) > 1 {
			indexes = reads.plan.IndexesUsed
		}
	}
	c := h.cursors.NewCursor(ctx, iter, &cursor.NewParams{
		Owner:       owner,
		Origin:      "find",
		Candidates:  candidates,
		FindKeys:    findKeys,
		PlanSummary: summary,
		PlanIndexes: indexes,
		Budget:      cursorBudget,
		Cancel:      cancelCursor,
		Data: &findCursorData{
			keyPerCandidate: reads != nil && reads.plan.KeyPerCandidate,
			coll:            coll,
			qp:              qp,
			findParams:      params,
			textIndex:       textIndex,
			notifier:        notifier,
			notification:    notification,
		},
		DB:         params.DB,
		Collection: params.Collection,

		Type:            t,
		ShowRecordID:    params.ShowRecordId,
		NoCursorTimeout: params.NoCursorTimeout,
		Session:         cursorSession,
		Transaction:     lifetime,
	})

	cursorID := c.ID

	docs, exhausted, err := c.ReadBatchMeasured(params.BatchSize, examined, measuredKeys)
	if budget.Expired() {
		err = context.DeadlineExceeded
	}
	if err != nil {
		c.Close()
		return nil, handleMaxTimeMSError(indexHintError(err), params.MaxTimeMS, "find")
	}

	h.L.DebugContext(
		ctx,
		"Got first batch",
		slog.Int64("cursor_id", cursorID),
		slog.String("type", c.Type.String()),
		slog.Int("count", len(docs)),
		slog.Int64("batch_size", params.BatchSize),
		slog.Bool("single_batch", params.SingleBatch),
	)

	if params.SingleBatch || exhausted {
		// Close the consumed iterator either way (Close is idempotent and, for a tailable
		// cursor, does NOT remove it from the registry — getMore installs a fresh iterator
		// via Reset).
		c.Close()

		// A tailable / awaitData cursor must STAY OPEN when there is simply no more data
		// *yet*: an idle tail returns an empty or under-full first batch, but the client
		// keeps the cursor alive with getMore to wait for new data. Previously such a
		// cursor was removed here and the response returned id=0, so a client tailing an
		// otherwise-idle capped collection (e.g. a Meteor 3 driver tailing local.oplog.rs)
		// re-issued find continuously — a fresh find, and a fresh collection scan, roughly
		// every 100ms. Keep it registered with its non-zero id so the client resumes with
		// getMore instead. Only a Normal cursor (or an explicit SingleBatch request) is
		// exhausted here.
		tailable := c.Type == cursor.Tailable || c.Type == cursor.TailableAwait
		if !tailable || params.SingleBatch {
			if c.Type != cursor.Normal {
				h.cursors.CloseAndRemove(c)
			}

			// let the client know that there are no more results
			cursorID = 0
		}
	}

	c.RecordBatch(len(docs))

	firstBatch := types.MakeArray(len(docs))
	for _, doc := range docs {
		firstBatch.Append(doc)
	}

	return h.operationReply(connCtx, document,
		must.NotFail(types.NewDocument(
			"cursor", must.NotFail(types.NewDocument(
				"firstBatch", firstBatch,
				"id", cursorID,
				"ns", params.DB+"."+params.Collection,
			)),
			"ok", float64(1),
		)),
	)
}

type findCursorData struct {
	keyPerCandidate bool
	tailMu          sync.Mutex
	coll            backends.Collection
	qp              *backends.QueryParams
	findParams      *common.FindParams
	textIndex       *common.TextIndex
	notifier        oplogNotifier
	notification    <-chan struct{}
}

// parseFindParams parses and binds the expressions shared by find and explain.
func (h *Handler) parseFindParams(ctx context.Context, document *types.Document) (*common.FindParams, error) {
	spec, err := parseCommandCollation(document)
	if err != nil {
		return nil, err
	}
	params, err := common.GetFindParams(document, h.L)
	if err != nil {
		return nil, err
	}
	if err := validateTextIndexHint(params.Filter, params.Hint); err != nil {
		return nil, err
	}
	if err := parseFindNaturalOrder(params); err != nil {
		return nil, err
	}
	if err := common.ValidateSortKeyProjection(params.Projection, params.Sort); err != nil {
		return nil, err
	}
	if params.NaturalDirection != 0 && common.FilterHasText(params.Filter) {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$natural sort is not allowed with a $text query")
	}

	// Use the canonical binary representation even for explicit "simple".
	params.Collation = nil
	if spec != nil {
		transform, err := readComparisonKey(spec)
		if err != nil {
			return nil, err
		}
		filter, err := stages.FindComparisonFilter(params.Filter)
		if err != nil {
			return nil, err
		}
		if err := params.SetFindCollation(spec, filter, transform); err != nil {
			return nil, err
		}
	}
	if params.Let != nil || referencesSystemVariables(params.Filter) || referencesSystemVariables(params.Projection) {
		ctx = params.WithFindCollation(ctx)
		vars, err := operators.ConstantBindingsContext(ctx, params.Let)
		if err != nil {
			return nil, err
		}
		h.bindSystemVariables(ctx, vars)
		params.Filter, err = stages.BindQueryExpressionsContext(ctx, params.Filter, vars)
		if err != nil {
			return nil, err
		}
		params.Projection, err = common.BindFindProjection(ctx, params.Projection, vars)
		if err != nil {
			return nil, err
		}
	}

	if err := common.ValidateQueryPredicates(params.WithFindCollation(ctx), params.Filter, true); err != nil {
		return nil, err
	}
	return params, nil
}

// parseFindNaturalOrder validates a natural sort or hint and keeps the scan
// direction distinct from a requested field sort.
func parseFindNaturalOrder(params *common.FindParams) error {
	hint, _ := params.Hint.(*types.Document)
	sortDir, err := findNaturalDirection(params.Sort, "sort")
	if err != nil {
		return err
	}
	hintDir, err := findNaturalDirection(hint, "hint")
	if err != nil {
		return err
	}
	if sortDir != 0 {
		if hintDir != 0 && hintDir != sortDir {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$natural hint and sort directions must match")
		}
		if hintDir == 0 && (hint.Len() != 0 || params.Hint != nil && hint == nil) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "an index hint is incompatible with a $natural sort")
		}
		params.Sort = nil
		hintDir = sortDir
	}
	if hintDir != 0 && (params.Min.Len() != 0 || params.Max.Len() != 0) {
		return handlererrors.NewCommandErrorMsg(291, "min and max are incompatible with $natural")
	}
	if params.Tailable && hintDir < 0 {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "tailable cursors require forward natural order")
	}
	params.NaturalDirection = hintDir
	return nil
}

func findNaturalDirection(spec *types.Document, option string) (int64, error) {
	if spec.Len() == 0 || !spec.Has("$natural") {
		return 0, nil
	}
	if spec.Len() != 1 {
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$natural cannot be combined with other "+option+" keys")
	}
	value := must.NotFail(spec.Get("$natural"))
	direction, err := handlerparams.GetWholeNumberParam(value)
	if err != nil || direction != 1 && direction != -1 {
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$natural "+option+" must be 1 or -1")
	}
	return direction, nil
}

// permitsPointLookupSort recognizes the literal _id shape used by MongoDB's
// point-query plans. Keep the sort specification for normal syntax validation.
func permitsPointLookupSort(command *types.Document, params *common.FindParams) bool {
	if params.NaturalDirection != 0 || params.Filter.Len() != 1 || params.Sort.Len() == 0 || params.Sort.Has("$natural") ||
		params.Skip != 0 || params.ShowRecordId || params.Tailable {
		return false
	}
	// The parser deliberately ignores these options. Read the original
	// command here since even an ignored hint can rule out the shortcut.
	for _, key := range []string{"hint", "min", "max"} {
		value, err := command.Get(key)
		if err != nil {
			continue
		}
		if doc, ok := value.(*types.Document); !ok || doc.Len() != 0 {
			return false
		}
	}

	id, err := params.Filter.Get("_id")
	if err != nil {
		return false
	}
	switch id := id.(type) {
	case *types.Document:
		return !strings.HasPrefix(id.Command(), "$")
	case int32, int64, float64, string, bool, time.Time, types.Timestamp, types.ObjectID, types.Binary:
		return true
	default:
		return false
	}
}

// peekPointLookup returns the filtered stream with its first two results
// replayable. If a backend returns multiple matches (for example, equal
// numeric IDs with different BSON encodings), normal sorting is still used.
func peekPointLookup(iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, bool, error) {
	var head []*types.Document
	oneOrNone := false
	for len(head) < 2 {
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			oneOrNone = true
			break
		}
		if err != nil {
			return nil, false, err
		}
		head = append(head, doc)
	}
	if oneOrNone {
		result := iterator.Values(iterator.ForSlice(head))
		closer.Add(result)
		return result, true, nil
	}

	result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		if len(head) != 0 {
			doc := head[0]
			head = head[1:]
			return struct{}{}, doc, nil
		}
		return iter.Next()
	})
	closer.Add(result)
	return result, false, nil
}

// makeFindQueryParams creates the backend's query parameters for the find command.
func (h *Handler) makeFindQueryParams(ctx context.Context, params *common.FindParams, cInfo *backends.CollectionInfo) (*backends.QueryParams, error) { //nolint:lll // for readability
	qp := &backends.QueryParams{
		Comment:   params.Comment,
		Operation: "find",
	}

	if params.NaturalDirection == 0 {
		var err error
		if qp.IndexHint, err = readIndexHint(params.Hint); err != nil {
			return nil, err
		}
	}

	bounded := params.Min.Len() != 0 || params.Max.Len() != 0
	if bounded {
		if params.Min.Len() != 0 && params.Max.Len() != 0 && !slices.Equal(params.Min.Keys(), params.Max.Keys()) {
			return nil, handlererrors.NewCommandErrorMsg(51176, "min and max must have the same field names in the same order")
		}
		if cInfo.Name != "" {
			if !cInfo.IndexBounds {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "index bounds are unavailable for this collection")
			}
			if qp.IndexHint == nil {
				return nil, indexHintError(backends.ErrIndexBoundsHintRequired)
			}
		}
		qp.Min, qp.Max = params.Min, params.Max
	}

	qp.OrderByIndex = qp.IndexHint != nil && cInfo.IndexBounds && params.Sort.Len() == 0 && !params.Tailable

	// Filters and computed projections can read fields their keys do not name.
	projection, inclusion, projectionErr := common.ValidateProjectionContext(params.WithFindCollation(ctx), params.Projection)
	if !bounded && !qp.OrderByIndex && projectionErr == nil && inclusion && !common.ProjectionNeedsWholeDocument(projection) && !filterNeedsWholeDocument(params.Filter) {
		// ProjectDocument always reads _id first because MongoDB includes it by
		// default and only then applies an explicit {_id: 0}. Keep it available in
		// both cases; omitting it makes the projection iterator panic.
		fields := map[string]struct{}{"_id": {}}
		collectDecodeFields(params.Projection, fields)
		collectDecodeFields(params.Filter, fields)
		collectDecodeFields(params.Sort, fields)
		qp.DecodeFields = make([]string, 0, len(fields))
		for field := range fields {
			qp.DecodeFields = append(qp.DecodeFields, field)
		}
		slices.Sort(qp.DecodeFields)
	}

	var err error
	if params.Filter != nil {
		if qp.Comment, err = common.GetOptionalParam(params.Filter, "$comment", qp.Comment); err != nil {
			return nil, err
		}
	}

	// An explicit index interval defines the scan. A second SQL predicate
	// could discard entries before key accounting and BSON filtering.
	// Keep the complete filter on params for the handler and explain.
	if params.Collation == nil && !bounded && !h.DisablePushdown {
		qp.Filter = params.Filter
	}

	if !h.EnableNestedPushdown && !h.NestedPushdownSuperset && qp.Filter != nil {
		qp.SparseFilter = qp.Filter
		qp.Filter = qp.Filter.DeepCopy()

		for _, k := range qp.Filter.Keys() {
			if !strings.ContainsRune(k, '.') {
				continue
			}

			qp.Filter.Remove(k)
		}
	}

	var textScoreSort bool
	if params.Sort, textScoreSort, err = common.ValidateFindSort(params.Sort, params.Filter); err != nil {
		var pathErr *types.PathError
		if errors.As(err, &pathErr) && pathErr.Code() == types.ErrPathElementEmpty {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrPathContainsEmptyElement,
				"Empty field names in path are not allowed",
				"find",
			)
		}

		return nil, err
	}

	switch {
	case params.NaturalDirection != 0:
		if cInfo.Name != "" && !cInfo.Capped() && !cInfo.NaturalOrder {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented,
				"$natural order is unavailable for this collection", "find")
		}
		// Sorting by $natural and hinting it both request a collection scan.
		qp.Filter = nil
		qp.SparseFilter = nil
		qp.Sort = must.NotFail(types.NewDocument("$natural", params.NaturalDirection))
	case !h.DisablePushdown && !qp.OrderByIndex && params.Sort.Len() == 0 && cInfo.Capped():
		qp.Sort = must.NotFail(types.NewDocument("$natural", int64(1)))
	}

	// The backend may apply the client's sort itself (backends.QueryResult.Ordered).
	if params.Collation == nil && !textScoreSort && !h.DisablePushdown && !params.PointLookupSort && params.Sort.Len() > 0 && qp.Sort.Len() == 0 && params.Sort.Keys()[0] != "$natural" {
		qp.OrderBy = params.Sort
	}

	// Limit pushdown is not applied if:
	//  - pushdown is disabled;
	//  - `filter` is set, it must fetch all documents to filter them in memory;
	//  - a non-natural `sort` is set and must run in memory;
	//  - `skip` is non-zero value, skip pushdown is not supported yet.
	if !bounded && !qp.OrderByIndex && !h.DisablePushdown && params.Filter.Len() == 0 && params.Sort.Len() == 0 && params.Skip == 0 {
		qp.Limit = params.Limit
	}

	h.L.DebugContext(ctx, fmt.Sprintf("Converted %+v for %+v to %+v.", params, cInfo, qp))

	return qp, nil
}

// collectDecodeFields records top-level document fields observable by a query.
// Operator documents are traversed; dotted paths require decoding their root.
func collectDecodeFields(doc *types.Document, fields map[string]struct{}) {
	if doc == nil {
		return
	}
	for _, key := range doc.Keys() {
		value := must.NotFail(doc.Get(key))
		if strings.HasPrefix(key, "$") {
			switch value := value.(type) {
			case *types.Document:
				collectDecodeFields(value, fields)
			case *types.Array:
				for i := 0; i < value.Len(); i++ {
					if branch, ok := must.NotFail(value.Get(i)).(*types.Document); ok {
						collectDecodeFields(branch, fields)
					}
				}
			}
			continue
		}
		root, _, _ := strings.Cut(strings.TrimSuffix(key, ".$"), ".")
		if root != "" {
			fields[root] = struct{}{}
		}
	}
}

// makeFindIter creates an iterator chain for the find command.
//
// Iter is passed from the backend's query.
// All iterators, including the initial one, are added to the passed closer,
// and the returned iterator is wrapped with it.
//
// ordered says the backend applied the sort (backends.QueryResult.Ordered).
//
//nolint:lll // for readability
func (h *Handler) makeFindIter(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, params *common.FindParams, ordered bool) (types.DocumentsIterator, error) { //nolint:lll // for readability
	return h.makeFindIterWithStage(ctx, iter, closer, params, ordered, nil)
}

func (h *Handler) makeFindIterWithStage(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, params *common.FindParams, ordered bool, stage aggregations.Stage) (types.DocumentsIterator, error) {
	closer.Add(iter)
	ctx = params.WithFindCollation(ctx)
	if stage == nil {
		iter = common.FilterIterator(ctx, iter, closer, params.Filter)
	} else {
		var err error
		iter, err = stage.Process(ctx, iter, closer)
		if err != nil {
			closer.Close()
			return nil, err
		}
		ordered = false
	}

	sortDoc := params.Sort
	ctx = common.WithFindTextSort(ctx, params.Filter)
	if params.PointLookupSort && sortDoc.Len() != 0 {
		replayed, oneOrNone, err := peekPointLookup(iter, closer)
		if err != nil {
			closer.Close()
			return nil, err
		}
		iter = replayed
		if oneOrNone {
			sortDoc = nil
		}
	}
	var err error
	switch {
	case ordered && sortDoc.Len() != 0:
		// The backend sorted it: stream, unless a document it could not sort
		// comes first (common.OrderedSortIterator).
		keep := int64(0)
		if params.Limit > 0 && params.Skip <= math.MaxInt64-params.Limit {
			keep = params.Skip + params.Limit
		}

		iter, err = common.OrderedSortIterator(ctx, iter, closer, sortDoc, keep)
	case sortDoc.Len() != 0 && params.Limit > 0 && params.Skip <= math.MaxInt64-params.Limit:
		iter, err = common.SortLimitIterator(ctx, iter, closer, sortDoc, params.Skip+params.Limit)
	default:
		iter, err = common.SortIterator(ctx, iter, closer, sortDoc)
	}
	if err != nil {
		closer.Close()

		var pathErr *types.PathError
		if errors.As(err, &pathErr) && pathErr.Code() == types.ErrPathElementEmpty {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrPathContainsEmptyElement,
				"Empty field names in path are not allowed",
				"find",
			)
		}

		return nil, lazyerrors.Error(err)
	}

	iter = common.SkipIterator(iter, closer, params.Skip)

	iter = common.LimitIterator(iter, closer, params.Limit)

	if params.Sort.Len() > 0 && params.Projection.Len() > 0 {
		ctx, err = common.WithProjectionSort(ctx, params.Sort)
		if err != nil {
			closer.Close()
			return nil, err
		}
	}
	if params.ReturnKey {
		iter, err = common.ReturnKeyIterator(ctx, iter, params.Projection)
	} else {
		iter, err = common.ProjectionIterator(ctx, iter, closer, params.Projection, params.Filter)
	}
	if err != nil {
		closer.Close()
		return nil, lazyerrors.Error(err)
	}

	return iterator.WithClose(iter, closer.Close), nil
}

// validateTextIndexHint rejects an explicit index request for a text query.
func validateTextIndexHint(filter *types.Document, hint any) error {
	if hint == nil {
		return nil
	}
	if pattern, ok := hint.(*types.Document); ok && pattern.Len() == 0 {
		return nil
	}
	if common.FilterHasText(filter) {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "hint is not allowed with a $text query")
	}
	return nil
}

// readIndexHint accepts the wire forms shared by read commands.
func readIndexHint(value any) (any, error) {
	switch hint := value.(type) {
	case nil:
	case string:
		return hint, nil
	case *types.Document:
		// Natural scan direction is handled separately by find.
		if direction, err := findNaturalDirection(hint, "hint"); err != nil || direction != 0 {
			return nil, err
		}
		if hint.Len() != 0 {
			return hint, nil
		}
	default:
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "hint must be an index name or a key pattern")
	}
	return nil, nil
}

// indexHintError maps storage index selection failures to command errors.
func indexHintError(err error) error {
	switch {
	case errors.Is(err, backends.ErrIndexBoundsHintRequired):
		return handlererrors.NewCommandErrorMsg(291, err.Error())
	case errors.Is(err, backends.ErrParallelIndexArrays):
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrCannotIndexParallelArrays, err.Error())
	case errors.Is(err, backends.ErrIndexBoundsAmbiguousPath):
		return handlererrors.NewCommandErrorMsg(16746, err.Error())
	case errors.Is(err, backends.ErrIndexBoundsFields):
		return handlererrors.NewCommandErrorMsg(51174, err.Error())
	case errors.Is(err, backends.ErrIndexBoundsOrder):
		return handlererrors.NewCommandErrorMsg(51175, err.Error())
	case errors.Is(err, backends.ErrIndexHintNotFound):
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, err.Error())
	case errors.Is(err, backends.ErrIndexHintAmbiguous):
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrIndexNotFound, err.Error())
	case errors.Is(err, backends.ErrIndexHintUnsupported):
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, err.Error())
	default:
		return err
	}
}

// handleMaxTimeMSError returns the MaxTimeMSExpired error if provided error is a result of context cancellation.
// The MaxTimeMSExpired error won't be returned if maxTimeMS wasn't set.
func handleMaxTimeMSError(err error, maxTimeMS int64, cmd string) error {
	switch {
	case err == nil:
		return nil
	case maxTimeMS != 0 && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)):
		return maxTimeMSExpiredError(cmd)
	default:
		return lazyerrors.Error(err)
	}
}

func maxTimeMSExpiredError(cmd string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(
		handlererrors.ErrMaxTimeMSExpired,
		"Executor error during "+cmd+" command :: caused by :: operation exceeded time limit",
		cmd,
	)
}

// validateBoundCollation checks string-bearing endpoints before either
// explain or find can interpret them in a different index ordering.
func validateBoundCollation(ctx context.Context, coll backends.Collection, qp *backends.QueryParams, collation any) error {
	spec, _ := collation.(*types.Document)
	if qp.IndexHint == nil || !hasCollatableBound(qp.Min) && !hasCollatableBound(qp.Max) {
		return nil
	}
	indexes, err := coll.ListIndexes(ctx, nil)
	if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var keys []backends.IndexKeyPair
	name, byName := qp.IndexHint.(string)
	if !byName {
		keys, err = processIndexKey("find", qp.IndexHint.(*types.Document))
		if err != nil {
			return err
		}
	}
	var selected *backends.IndexInfo
	for i := range indexes.Indexes {
		index := &indexes.Indexes[i]
		if index.Hidden || byName && index.Name != name || !byName && !slices.Equal(index.Key, keys) {
			continue
		}
		if selected != nil {
			return indexHintError(backends.ErrIndexHintAmbiguous)
		}
		selected = index
	}
	if selected != nil && !indexCollationsEqual(selected.Collation, spec) {
		return handlererrors.NewCommandErrorMsg(51174, "The hinted index collation does not match the string bounds")
	}
	return nil
}

func hasCollatableBound(bound *types.Document) bool {
	for _, value := range bound.Values() {
		switch value.(type) {
		case string, *types.Array, *types.Document:
			return true
		}
	}
	return false
}

// planFindIndex is shared by find and both explain modes. An explicit
// interval must still have an explicit hint, even if an index is eligible.
func (h *Handler) planFindIndex(ctx context.Context, coll backends.Collection, qp *backends.QueryParams, p *common.FindParams, info *backends.CollectionInfo) error {
	if err := validateBoundCollation(ctx, coll, qp, p.Collation); err != nil {
		return err
	}
	spec, _ := p.Collation.(*types.Document)
	if spec == nil || p.Hint != nil || p.NaturalDirection != 0 || p.Tailable || h.DisablePushdown ||
		!info.IndexBounds || info.Name == "" || info.Capped() || info.TimeSeries != nil || info.TimeSeriesBucket ||
		p.Filter.Len() == 0 && p.Sort.Len() == 0 {
		return nil
	}
	list, err := coll.ListIndexes(ctx, &backends.ListIndexesParams{CatalogOrder: true})
	if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	p.SelectCollatedIndex(qp, list.Indexes, func(index *types.Document) bool { return indexCollationsEqual(index, spec) })
	return nil
}

func geoFindContext(ctx context.Context, p *common.FindParams) context.Context {
	spec, _ := p.Collation.(*types.Document)
	return withGeoCollation(p.WithFindCollation(ctx), spec)
}
