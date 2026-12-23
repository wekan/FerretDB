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
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/clientconn/cursor"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/wire"
	"github.com/FerretDB/wire/wirebson"
)

const profileCollection = backends.ProfileCollectionName

// Levels belong to individual databases. Sampling settings are server-wide.
type databaseProfiler struct {
	// Retention is serialized by the mutation gate, including profile and drop.
	retention map[string]profileUsage
	enabled   atomic.Bool
	mu        sync.RWMutex
	levels    map[string]int32
	filters   map[string]*common.ProfileFilter
	slow      int32
	rate      float64
}

func (p *databaseProfiler) level(db string) int32 {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.levels[db]
}

func (p *databaseProfiler) forget(db string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.retention, db)
	delete(p.levels, db)
	delete(p.filters, db)
	p.enabled.Store(len(p.levels) > 0)
}

func profileNumber(doc *types.Document, key string) (float64, error) {
	v, _ := doc.Get(key)
	n, ok := operators.PercentileNumericValue(v)
	if !ok {
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "profile."+key+" must be numeric")
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "profile."+key+" must be finite")
	}
	return n, nil
}

// MsgProfile configures profiling or returns the current settings.
func (h *Handler) MsgProfile(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	doc, err := opMsgDocument(msg)
	if err != nil {
		return nil, err
	}
	name, err := common.GetRequiredParam[string](doc, "$db")
	if err != nil {
		return nil, err
	}
	n, err := profileNumber(doc, "profile")
	if err != nil {
		return nil, err
	}
	if math.Trunc(n) != n || n < math.MinInt32 || n > math.MaxInt32 {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "profile level must be an integer")
	}
	level := int32(n)
	p := &h.profiler
	p.mu.RLock()
	filter := p.filters[name]
	slow, rate, previous := p.slow, p.rate, p.levels[name]
	p.mu.RUnlock()
	reply := must.NotFail(types.NewDocument("was", previous, "slowms", slow, "sampleRate", rate, "ok", float64(1)))
	if filter != nil {
		reply.Set("filter", filter.Document())
	}
	if raw, e := doc.Get("filter"); e == nil {
		switch v := raw.(type) {
		case *types.Document:
			filter, err = common.CompileProfileFilter(v)
			if err != nil {
				return nil, err
			}
		case string:
			if v != "unset" {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Expected an object, or the string 'unset'.")
			}
			filter = nil
		default:
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Expected an object, or the string 'unset'.")
		}
	}
	if doc.Has("slowms") {
		v, err := profileNumber(doc, "slowms")
		if err != nil {
			return nil, err
		}
		if math.Trunc(v) != v || v < math.MinInt32 || v > math.MaxInt32 {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "slowms must be a 32-bit integer")
		}
		slow = int32(v)
	}
	if doc.Has("sampleRate") {
		rate, err = profileNumber(doc, "sampleRate")
		if err != nil {
			return nil, err
		}
		if rate < 0 || rate > 1 {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "'sampleRate' must be between 0.0 and 1.0 inclusive")
		}
	}
	if level == 1 || level == 2 {
		db, err := h.Backend.Database(name)
		if err != nil {
			return nil, err
		}
		list, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: profileCollection})
		if err != nil {
			return nil, err
		}
		if len(list.Collections) == 0 {
			if err := db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: profileCollection, CappedSize: 1 << 20, CappedDocuments: 4096}); err != nil {
				return nil, err
			}
		} else if !list.Collections[0].Capped() {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "system.profile must be capped")
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.slow, p.rate = slow, rate
	if filter == nil {
		delete(p.filters, name)
	} else {
		if p.filters == nil {
			p.filters = make(map[string]*common.ProfileFilter)
		}
		p.filters[name] = filter
	}
	switch level {
	case 0:
		delete(p.retention, name)
		delete(p.levels, name)
	case 1, 2:
		p.levels[name] = level
	}
	p.enabled.Store(len(p.levels) > 0)
	return documentOpMsg(reply)
}

type profileReadKey struct{}
type profileRead struct {
	batchKeys               cursor.KeyCount
	execution               *cursor.AggregateStats
	stats                   *explainReadStats
	journal                 *int64
	pending                 *backends.QueryPlanStats
	pendingStart, writeKeys int64
	statement               cursor.AggregateStats
	unknownKeys             bool
	writePlans              []string
	unknownPlan             bool
	findBatch               bool
}

// Storage can defer plan selection until the first read, even for empty results.
type profiledSource struct {
	types.DocumentsIterator
	execution       *cursor.AggregateStats
	plan            *backends.QueryPlanStats
	keyPerCandidate bool
	ctx             context.Context
	qp              *backends.QueryParams
	count           func(context.Context, *types.Document) (int, error)
}

// profilePlanCounter counts a row once per matching index, even when storage
// merges the row IDs before returning candidates.
func profilePlanCounter(p *common.FindParams, plan *backends.QueryPlanStats) func(context.Context, *types.Document) (int, error) {
	if len(plan.UnionIndexes) == 0 {
		return profileKeyCounter(p, plan.SingleIndex, plan.DecodedFields)
	}
	filters := plan.UnionFilters
	if filters == nil {
		filters = common.ProfileUnionFilters(p.Filter, plan.UnionIndexes)
	}
	if len(filters) != len(plan.UnionIndexes) {
		return nil
	}
	var counts []func(context.Context, *types.Document) (int, error)
	for i, filter := range filters {
		scan := *p
		scan.Filter = filter
		index := &plan.UnionIndexes[i]
		spec, _ := scan.Collation.(*types.Document)
		if !indexCollationsEqual(index.Collation, spec) && common.FilterUsesStringComparison(filter) {
			return nil
		}
		var count func(context.Context, *types.Document) (int, error)
		if slices.ContainsFunc(index.Key, func(k backends.IndexKeyPair) bool { return k.Hashed }) {
			count = common.HashUnionKeyCounter(filter, index, plan.DecodedFields)
		} else {
			count = profileKeyCounter(&scan, index, plan.DecodedFields)
		}
		if count == nil {
			return nil
		}
		counts = append(counts, count)
	}
	return func(ctx context.Context, doc *types.Document) (int, error) {
		total := 0
		for _, count := range counts {
			n, err := count(ctx, doc)
			if err != nil {
				return 0, err
			}
			total += n
		}
		return total, nil
	}
}

// profileKeyCounter compares private key values in index order. Keep the
// source BSON intact for later filtering, projection and cursor batches.
func profileKeyCounter(p *common.FindParams, index *backends.IndexInfo, decoded []string) func(context.Context, *types.Document) (int, error) {
	if index == nil || index.Collation.Len() == 0 && p.Collation == nil {
		return common.FindKeyCounter(p, index, decoded)
	}
	spec, _ := p.Collation.(*types.Document)
	scan := *p
	scan.Collation = nil
	if !indexCollationsEqual(index.Collation, spec) && common.FilterUsesStringComparison(scan.Filter) {
		// A mismatched string comparison is a residual predicate.
		scan.Filter = nil
	}
	if index.Collation.Len() == 0 {
		return common.FindKeyCounter(&scan, index, decoded)
	}
	encode, err := readComparisonKey(index.Collation)
	if err != nil {
		return nil
	}
	return common.CollatedKeyCounter(&scan, index, decoded, encode)
}

func (s *profiledSource) Next() (struct{}, *types.Document, error) {
	key, doc, err := s.DocumentsIterator.Next()
	if p := s.plan; p != nil {
		s.plan = nil
		if (p.SingleIndex != nil || len(p.UnionIndexes) > 0) && p.Summary != "" && !s.qp.OnlyRecordIDs && s.qp.DistinctField == "" {
			params := &common.FindParams{Filter: s.qp.Filter, Min: s.qp.Min, Max: s.qp.Max}
			if p.LookupFilter != nil {
				params.Filter = p.LookupFilter
			}
			s.count = profilePlanCounter(params, p)
		}
		s.qp = nil
		switch {
		case s.count != nil:
			s.execution.Seeks++
		case p.KeyPerCandidate:
			s.keyPerCandidate = true
			s.execution.Seeks++
		case p.Summary == "COLLSCAN":
			s.execution.Scans++
		default:
			s.execution.UnknownKeys = true
		}
		for _, name := range p.IndexesUsed {
			if !slices.Contains(s.execution.Indexes, name) {
				s.execution.Indexes = append(s.execution.Indexes, name)
			}
		}
	}
	if err == nil {
		s.execution.Tracked++
		if s.count != nil && !s.execution.UnknownKeys {
			n, countErr := s.count(s.ctx, doc)
			if countErr != nil {
				s.execution.UnknownKeys = true
			} else {
				s.execution.Keys += int64(n)
			}
		} else if s.keyPerCandidate {
			s.execution.Keys++
		}
	}
	return key, doc, err
}

// profileInput counts logical keys before a pipeline or write filter
// consumes the source. Keep a snapshot for plans resolved on first read.
func profileInput(ctx context.Context, source types.DocumentsIterator, candidates *int64, execution *cursor.AggregateStats, qp *backends.QueryParams) types.DocumentsIterator {
	if execution != nil && qp.PlanStats != nil {
		snapshot := *qp
		source = &profiledSource{DocumentsIterator: source, execution: execution, plan: qp.PlanStats, ctx: ctx, qp: &snapshot}
	}
	return iterator.WithCount(source, candidates)
}

func finishAggregateProfile(ctx context.Context, execution *cursor.AggregateStats) {
	if r, ok := ctx.Value(profileReadKey{}).(*profileRead); ok {
		r.execution = execution
	}
}

// A change stream reads journal records, including events later filtered out.
func profileJournalRead(ctx context.Context, examined int64) {
	if r, ok := ctx.Value(profileReadKey{}).(*profileRead); ok {
		r.journal = &examined
	}
}

// Only attach measurements to requests with an instrumented source.
func measureProfileRead(ctx context.Context) *explainReadStats {
	r, _ := ctx.Value(profileReadKey{}).(*profileRead)
	if r == nil {
		return nil
	}
	if r.stats == nil {
		r.stats = new(explainReadStats)
	}
	return r.stats
}

// queryWriteTargets measures only executed statement scans. A batch may
// reuse a cached retry result for some statements and execute the rest.
func queryWriteTargets(ctx context.Context, c backends.Collection, qp *backends.QueryParams) (*backends.QueryResult, error) {
	r, _ := ctx.Value(profileReadKey{}).(*profileRead)
	if r == nil {
		return c.Query(ctx, qp)
	}
	var plan backends.QueryPlanStats
	qp.PlanStats = &plan
	result, err := c.Query(ctx, qp)
	if err != nil {
		return nil, err
	}
	if r.stats == nil {
		r.stats = new(explainReadStats)
	}
	r.finishWritePlan()
	r.statement = cursor.AggregateStats{}
	result.Iter = profileInput(ctx, result.Iter, &r.stats.candidates, &r.statement, qp)
	r.pending = &plan
	r.pendingStart = r.stats.candidates
	return result, nil
}

// SQLite reports index names on the first iterator read. Merge each plan
// after consumption, before the next statement or the final profile write.
func (r *profileRead) finishWritePlan() {
	plan := r.pending
	if plan == nil {
		return
	}
	r.pending = nil
	r.statement.Examined = r.stats.candidates - r.pendingStart
	if keys := r.statement.KeyTotal(); keys.Known {
		r.writeKeys += keys.Value
	} else {
		r.unknownKeys = true
	}
	if plan.Summary == "" {
		r.unknownPlan = true
	} else if !r.unknownPlan && !slices.Contains(r.writePlans, plan.Summary) {
		r.writePlans = append(r.writePlans, plan.Summary)
	}
	if plan.IndexesUsed != nil {
		indexes := r.stats.plan.IndexesUsed
		if indexes == nil {
			indexes = make([]string, 0, len(plan.IndexesUsed))
		}
		for _, index := range plan.IndexesUsed {
			if !slices.Contains(indexes, index) {
				indexes = append(indexes, index)
			}
		}
		r.stats.plan.IndexesUsed = indexes
	}
}

type profileModifyKey struct{}

// The reply's lastErrorObject.n includes unchanged matches. Capture the
// actual outcome during execution without retaining either document image.
type profileModify struct {
	executed, remove                     bool
	matched, modified, upserted, deleted int32
}

func (m *profileModify) appendTo(doc *types.Document) {
	if !m.executed {
		return
	}
	if m.remove {
		doc.Set("ndeleted", m.deleted)
		return
	}
	doc.Set("nMatched", m.matched)
	doc.Set("nModified", m.modified)
	doc.Set("nUpserted", m.upserted)
}

// Capture only namespace, timing and result statistics. Neither client-supplied documents nor
// authentication fields should enter the profiler.
func (h *Handler) profileCommand(name string, inner func(context.Context, *wire.OpMsg) (*wire.OpMsg, error)) func(context.Context, *wire.OpMsg) (*wire.OpMsg, error) {
	return func(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
		p := &h.profiler
		if !p.enabled.Load() {
			return inner(ctx, msg)
		}
		header, err := msg.Section0()
		if err != nil {
			return nil, err
		}
		db, _ := header.Get("$db").(string)
		collection, _ := header.Get(name).(string)
		if name == "getMore" {
			collection, _ = header.Get("collection").(string)
		}
		if collection == "" || strings.HasPrefix(collection, "system.") || p.level(db) == 0 {
			return inner(ctx, msg)
		}
		switch name {
		case "find", "getMore", "aggregate", "count", "distinct", "update", "delete", "findAndModify", "findandmodify":
			ctx = context.WithValue(ctx, profileReadKey{}, new(profileRead))
			if name == "findAndModify" || name == "findandmodify" {
				ctx = context.WithValue(ctx, profileModifyKey{}, new(profileModify))
			}
		}
		start := time.Now()
		reply, err := inner(ctx, msg)
		var failure handlererrors.ErrorCode
		if err != nil {
			failure = profileFailure(ctx, err)
			if failure == 0 {
				return reply, err
			}
		} else if reply == nil {
			return reply, nil
		}
		id, _ := header.Get("getMore").(int64)
		command := must.NotFail(types.NewDocument(name, collection, "$db", db))
		if inTransaction(ctx) {
			command.Set("autocommit", false)
			command.Set("txnNumber", header.Get("txnNumber"))
			if header.Get("startTransaction") == true {
				command.Set("startTransaction", true)
			}
		}
		h.recordProfile(ctx, db, collection, name, start, id, reply, failure, command)
		return reply, err
	}
}

// Use the wire error classification without building an error document.
// Per-statement write errors are distinct from failed commands.
func profileFailure(ctx context.Context, err error) handlererrors.ErrorCode {
	failure, ok := handlererrors.ProtocolError(err).(*handlererrors.CommandError)
	if !ok {
		return 0
	}
	code := failure.Code()
	switch code {
	case handlererrors.ErrUnauthorized, handlererrors.ErrAuthenticationFailed, handlererrors.ErrCursorNotFound, handlererrors.ErrInvalidNamespace:
		return 0
	case handlererrors.ErrFailedToParse, handlererrors.ErrTypeMismatch, handlererrors.ErrUnrecognizedPipelineStage, handlererrors.ErrStageInvalid:
		// A type error can also occur while evaluating an expression.
		if r, ok := ctx.Value(profileReadKey{}).(*profileRead); !ok || r.stats == nil {
			return 0
		}
	}
	return code
}

func (h *Handler) recordProfile(ctx context.Context, dbName, collection, name string, start time.Time, id int64, reply *wire.OpMsg, failure handlererrors.ErrorCode, command *types.Document) {
	now := time.Now()
	millis := now.Sub(start).Milliseconds()
	p := &h.profiler
	p.mu.RLock()
	filter := p.filters[dbName]
	level, slow, rate := p.levels[dbName], p.slow, p.rate
	p.mu.RUnlock()
	if level == 0 || level == 1 && filter == nil && (millis < int64(slow) || rand.Float64() >= rate) {
		return
	}
	// A completed cursor may already have canceled its operation context.
	// Bound the independent profiling write so a busy writer cannot stall the caller.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 250*time.Millisecond)
	defer cancel()
	op := "command"
	switch name {
	case "find":
		op = "query"
	case "getMore":
		op = "getmore"
	case "insert", "update":
		op = name
	case "delete":
		op = "remove"
	}
	doc := must.NotFail(types.NewDocument("_id", types.NewObjectID(), "ts", now.UTC(), "op", op, "ns", dbName+"."+collection, "millis", millis, "command", command))
	if failure != 0 {
		doc.Set("ok", float64(0))
		doc.Set("errCode", int32(failure))
		doc.Set("errName", failure.WireName())
		doc.Set("errMsg", "[redacted]")
		if name == "getMore" && id != 0 {
			doc.Set("cursorid", id)
		}
	} else if m, ok := ctx.Value(profileModifyKey{}).(*profileModify); ok {
		m.appendTo(doc)
	} else if result, err := reply.Section0(); err == nil {
		profileResults(doc, name, id, result)
	}
	if r, ok := ctx.Value(profileReadKey{}).(*profileRead); ok {
		if r.journal != nil {
			doc.Set("nJournalRecordsExamined", *r.journal)
			doc.Set("docsExamined", *r.journal)
		} else if r.stats != nil {
			r.finishWritePlan()
			if !r.unknownPlan && len(r.writePlans) > 0 {
				r.stats.plan.Summary = strings.Join(r.writePlans, ", ")
			}
			if summary := r.stats.plan.Summary; summary != "" {
				doc.Set("planSummary", summary)
				switch {
				case len(r.writePlans) > 0 && !r.unknownKeys:
					doc.Set("keysExamined", r.writeKeys)
				case r.stats.plan.KeyPerCandidate && name != "aggregate":
					doc.Set("keysExamined", r.stats.candidates)
				case summary == "RECORD_STORE_FAST_COUNT" || summary == "COLLSCAN" && name != "aggregate" && (name != "getMore" || r.findBatch):
					doc.Set("keysExamined", int64(0))
				}
			}
			if r.batchKeys.Known {
				doc.Set("keysExamined", r.batchKeys.Value)
			}
			r.stats.addTo(doc)
			doc.Set("docsExamined", r.stats.candidates)
			if a := r.execution; a != nil {
				indexes := types.MakeArray(len(a.Indexes))
				for _, name := range a.Indexes {
					indexes.Append(name)
				}
				stats := must.NotFail(types.NewDocument(
					"isEOF", int32(1), "nReturned", a.Returned, "totalDocsExamined", a.Examined,
					"collectionScans", a.Scans, "indexesUsed", indexes,
				))
				if keys := a.KeyTotal(); keys.Known {
					stats.Set("totalKeysExamined", keys.Value)
				}
				doc.Set("execStats", stats)
			}
		}
	}
	if level == 1 && filter != nil {
		matched, err := filter.Match(ctx, doc)
		if err != nil || !matched {
			return
		}
	}
	if pending, ok := ctx.Value(transactionProfilesKey{}).(*transactionProfiles); ok {
		pending.add(dbName, doc)
		return
	}
	release, err := h.lockMutation(ctx)
	if err != nil {
		return
	}
	defer release()
	if p.level(dbName) == level {
		h.writeProfiles(ctx, dbName, []*types.Document{doc})
	}
}

type transactionProfilesKey struct{}

// The session serializes statements. Bound queued records to the default
// profiler collection size and retain only the redacted documents.
type transactionProfiles struct {
	size      int
	databases map[string][]*types.Document
}

func (p *transactionProfiles) add(db string, doc *types.Document) {
	size := int(bson.DocumentSize(doc))
	if p.size+size > 1<<20 {
		return
	}
	if p.databases == nil {
		p.databases = make(map[string][]*types.Document)
	}
	p.size += size
	p.databases[db] = append(p.databases[db], doc)
}

func (h *Handler) flushTransactionProfiles(ctx context.Context, p *transactionProfiles) {
	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	for db, docs := range p.databases {
		if ctx.Err() != nil {
			return
		}
		h.writeProfiles(ctx, db, docs)
	}
}

func (h *Handler) writeProfiles(ctx context.Context, dbName string, docs []*types.Document) {
	db, err := h.Backend.Database(dbName)
	if err != nil {
		return
	}
	coll, err := db.Collection(profileCollection)
	if err != nil {
		return
	}
	list, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: profileCollection})
	if err != nil || len(list.Collections) != 1 || !list.Collections[0].Capped() {
		return
	}
	info := list.Collections[0]
	usage := h.profiler.retention[dbName]
	// A record larger than the cap cannot be kept, even on its own.
	accepted := docs[:0]
	for _, doc := range docs {
		size := bson.DocumentSize(doc)
		if size <= info.CappedSize {
			usage.bytes += size
			usage.count++
			accepted = append(accepted, doc)
		}
	}
	if len(accepted) == 0 {
		return
	}
	delete(h.profiler.retention, dbName)
	if _, err := coll.InsertAll(ctx, &backends.InsertAllParams{Docs: accepted, ProfileUUID: info.UUID}); err != nil {
		return
	}
	count, err := coll.CountAll(ctx, new(backends.CountAllParams))
	if err != nil {
		return
	}
	if err := usage.reconcile(ctx, coll, &info, count.Count); err != nil {
		return
	}
	if h.profiler.retention == nil {
		h.profiler.retention = make(map[string]profileUsage)
	}
	h.profiler.retention[dbName] = usage
}

// profileResults copies only server-generated counters. Never retain batch documents or upsert keys.
func profileResults(doc *types.Document, name string, id int64, result *wirebson.Document) {
	switch name {
	case "insert", "delete", "update":
		n, ok := result.Get("n").(int32)
		if !ok {
			return
		}
		switch name {
		case "insert":
			doc.Set("ninserted", n)
		case "delete":
			doc.Set("ndeleted", n)
		case "update":
			var added int32
			if a := profileArray(result.Get("upserted")); a != nil {
				added = int32(a.Len())
			}
			doc.Set("nMatched", n-added)
			doc.Set("nUpserted", added)
			if modified, ok := result.Get("nModified").(int32); ok {
				doc.Set("nModified", modified)
			}
		}
	case "find", "aggregate", "getMore":
		cursor, ok := result.Get("cursor").(*wirebson.Document)
		if !ok {
			raw, ok := result.Get("cursor").(wirebson.RawDocument)
			if !ok {
				return
			}
			var err error
			cursor, err = raw.Decode()
			if err != nil {
				return
			}
		}
		next, ok := cursor.Get("id").(int64)
		if !ok {
			return
		}
		key := "firstBatch"
		if name == "getMore" {
			key = "nextBatch"
		} else {
			id = next
		}
		if batch := profileArray(cursor.Get(key)); batch != nil {
			doc.Set("nreturned", int32(batch.Len()))
		}
		if id != 0 {
			doc.Set("cursorid", id)
		}
		if next == 0 {
			doc.Set("cursorExhausted", true)
		}
	}
}

// Decode only the outer array. Keep potentially large nested documents in raw form.
func profileArray(value any) *wirebson.Array {
	switch a := value.(type) {
	case *wirebson.Array:
		return a
	case wirebson.RawArray:
		decoded, err := a.Decode()
		if err == nil {
			return decoded
		}
	}
	return nil
}
