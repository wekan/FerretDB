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

package backends

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	otelcodes "go.opentelemetry.io/otel/codes"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// DefaultIndexName is a name of the index that is created when a collection is created.
// This index defines document's primary key.
const DefaultIndexName = "_id_"

// Collection is a generic interface for all backends for accessing collection.
//
// Collection object should be stateless and temporary;
// all state should be in the Backend that created Database instance that created this Collection instance.
// Handler can create and destroy Collection objects on the fly.
// Creating a Collection object does not imply the creation of the database or collection.
//
// Collection methods should be thread-safe.
//
// See collectionContract and its methods for additional details.
type Collection interface {
	Query(context.Context, *QueryParams) (*QueryResult, error)
	Explain(context.Context, *ExplainParams) (*ExplainResult, error)
	InsertAll(context.Context, *InsertAllParams) (*InsertAllResult, error)
	UpdateAll(context.Context, *UpdateAllParams) (*UpdateAllResult, error)
	DeleteAll(context.Context, *DeleteAllParams) (*DeleteAllResult, error)

	Stats(context.Context, *CollectionStatsParams) (*CollectionStatsResult, error)
	CountAll(context.Context, *CountAllParams) (*CountAllResult, error)
	Compact(context.Context, *CompactParams) (*CompactResult, error)

	ListIndexes(context.Context, *ListIndexesParams) (*ListIndexesResult, error)
	CreateIndexes(context.Context, *CreateIndexesParams) (*CreateIndexesResult, error)
	DropIndexes(context.Context, *DropIndexesParams) (*DropIndexesResult, error)
}

// collectionContract implements Collection interface.
type collectionContract struct {
	c Collection
}

// CollectionContract wraps Collection and enforces its contract.
//
// All backend implementations should use that function when they create new Collection instances.
// The handler should not use that function.
//
// See collectionContract and its methods for additional details.
func CollectionContract(c Collection) Collection {
	return &collectionContract{
		c: c,
	}
}

// QueryParams represents the parameters of Collection.Query method.
type QueryParams struct {
	// Lookup marks a foreign candidate read with an exact join recheck.
	Lookup bool
	// VectorPrefilter marks necessary conditions rechecked before ranking.
	VectorPrefilter bool
	// SparseFilter retains dotted predicates for membership proofs only.
	SparseFilter *types.Document
	// IndexHint is an optional index name or key pattern for capable backends.
	IndexHint any
	// IndexKeyFilter narrows expanded tuples before candidate accounting.
	// The handler still rechecks the full predicate on the source document.
	IndexKeyFilter func([]any) bool `json:"-"`
	Min, Max       *types.Document
	// OrderByIndex requests BSON index-key order for a hinted find without an explicit sort.
	OrderByIndex bool

	// MatchCollectionUUID restricts the read to the specified incarnation of
	// the named collection. Native change stream backends enforce it in SQL.
	MatchCollectionUUID string

	// PlanStats optionally receives plan information for the read that executes.
	PlanStats *QueryPlanStats

	// MeasureCollectionScan reports whether an unfiltered foreign read opened a collection.
	MeasureCollectionScan bool

	// StartRecordID is an inclusive lower bound for a forward tailable cursor
	// on a capped collection. Backends may ignore it; Cursor.Reset still seeks
	// the checkpoint before returning new documents.
	StartRecordID int64
	Filter        *types.Document
	Sort          *types.Document
	Limit         int64
	// DecodeFields lets document backends avoid recursively decoding fields that
	// the handler's inclusion projection, filter and sort cannot observe. Other
	// backends may ignore it and return complete documents.
	DecodeFields []string
	// DistinctField asks capable backends to collapse a top-level distinct key
	// before returning candidates. The handler still filters and deduplicates.
	DistinctField string
	// Operation is a value-free command name used by opt-in query-shape logs.
	Operation string

	OnlyRecordIDs bool
	Comment       string

	// OrderBy is the client's sort (top-level fields, 1 or -1), which a
	// backend MAY apply; Sort above is the one it must. A backend that applies it
	// says so in QueryResult.Ordered.
	OrderBy *types.Document
}

// QueryPlanStats describes the storage plan used for a query.
type QueryPlanStats struct {
	// DecodedFields records the actual top-level fields returned by a
	// selective decoder. Leave empty when returning complete documents.
	DecodedFields []string
	// SingleIndex retains the key pattern only for a single reported access path.
	SingleIndex *IndexInfo
	// UnionIndexes retains distinct access paths only for a confirmed index union.
	UnionIndexes []IndexInfo
	// UnionFilters gives the corresponding logical bounds when the planner
	// knows which predicates each access path consumed.
	UnionFilters []*types.Document
	// LookupFilter excludes conditions proven to run after the index read.
	LookupFilter *types.Document
	// KeyPerCandidate marks a confirmed lookup where every logical key hit
	// yields one candidate before the handler rechecks BSON equality.
	KeyPerCandidate bool
	// HashPrefix is the exact BSON predicate for a compound hash lookup.
	HashPrefix *types.Document
	// IndexesUsed contains registered index names. Nil means the backend
	// did not report index information for an executed statement.
	IndexesUsed []string
	// Summary describes the source access path without SQL or predicate values.
	Summary string
}

// ExpressionRange describes the integer part of a BSON expression comparison.
// Keep missing fields and any type whose order cannot be proved in storage.
type ExpressionRange struct {
	Field    string
	Operator string
	Bound    int64
}

// DoubleComparison widens the integer cache interval for doubles. A cached
// >= 3 can represent > 2.25 or >= 2.75. Include the previous integer and
// round outwards to keep ties after conversion to a SQL number.
func (r ExpressionRange) DoubleComparison() (string, float64) {
	n := float64(r.Bound)
	switch r.Operator {
	case ">=":
		n--
	case ">":
	default:
		return "<=", math.Nextafter(n, math.Inf(1))
	}
	return ">=", math.Nextafter(n, math.Inf(-1))
}

// DecimalExclusions returns closed intervals of SJSON Decimal128 hex
// encodings that cannot satisfy any comparison sharing this cache key.
// Compare the magnitude only inside a single BID exponent. The ordinary
// layout has one sign bit, a biased 14-bit exponent and 113 coefficient
// bits. Leave steering encodings, infinities and NaNs to the BSON matcher.
func (r ExpressionRange) DecimalExclusions() string {
	lower := r.Operator == ">" || r.Operator == ">="
	n := r.Bound
	if r.Operator == ">=" {
		if n == math.MinInt64 {
			return "[]"
		}
		n--
	}
	// Reject magnitudes strictly below or above |n|, retaining endpoint
	// ties. For example >= 3 can represent > 2.25, so keep values >= 2.
	smaller := lower && n > 0 || !lower && n < 0
	negative := n < 0 || n == 0 && lower
	sign := 0
	if negative {
		sign = 1 << 14
	}
	var intervals [][2]string
	add := func(first, last int) {
		intervals = append(intervals, [2]string{fmt.Sprintf("%04x%028x", first*2, 0), fmt.Sprintf("%04x", last*2+1) + strings.Repeat("f", 28)})
	}
	if smaller {
		// The opposite sign and all magnitudes with exponent < -34 are
		// strictly below the nonzero integer magnitude.
		other := sign ^ (1 << 14)
		add(other, other+12287)
		add(sign, sign+6176-35)
	}
	// At exponent 19 or greater only zero can be within int64 range.
	// Leave these uncommon encodings eligible to avoid enumerating them.
	one := big.NewInt(1)
	maxCoeff := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 113), one)
	magnitude := new(big.Int).Abs(big.NewInt(n))
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(34), nil)
	divisor := big.NewInt(1)
	for exponent := -34; exponent <= 18; exponent++ {
		base := new(big.Int).Lsh(big.NewInt(int64(sign+6176+exponent)), 113)
		limit := new(big.Int).Mul(magnitude, scale)
		lo, hi := new(big.Int), new(big.Int).Set(maxCoeff)
		if smaller {
			hi.Sub(limit, one).Quo(hi, divisor)
			if hi.Cmp(maxCoeff) > 0 {
				hi.Set(maxCoeff)
			}
		} else {
			lo.Quo(limit, divisor).Add(lo, one)
		}
		if lo.Cmp(hi) <= 0 {
			intervals = append(intervals, [2]string{fmt.Sprintf("%032x", lo.Add(lo, base)), fmt.Sprintf("%032x", hi.Add(hi, base))})
		}
		if exponent < 0 {
			scale.Quo(scale, big.NewInt(10))
		} else {
			divisor.Mul(divisor, big.NewInt(10))
		}
	}
	return string(must.NotFail(json.Marshal(intervals)))
}

// ExcludedSJSONTypes lists only tags whose BSON sort order rules out a
// match against any finite number in the requested direction. Unknown
// tags, missing fields, and encoded decimal values stay eligible.
func (r ExpressionRange) ExcludedSJSONTypes() string {
	if r.Operator == ">" || r.Operator == ">=" {
		return `('minKey','undefined','null')`
	}
	return `('string','symbol','object','array','binData','objectId','bool','date','timestamp','regex','dbPointer','javascript','javascriptWithScope','maxKey')`
}

// IntegerExpressionRange recognizes a single field-to-number expression.
// Convert fractional bounds exactly, without rounding large integers to doubles.
func IntegerExpressionRange(filter *types.Document) (ExpressionRange, bool) {
	var r ExpressionRange
	if filter.Len() != 1 || !filter.Has("$expr") {
		return r, false
	}
	raw, _ := filter.Get("$expr")
	expr, ok := raw.(*types.Document)
	if !ok || expr.Len() != 1 {
		return r, false
	}
	op := expr.Command()
	raw, _ = expr.Get(op)
	args, ok := raw.(*types.Array)
	if !ok || args.Len() != 2 {
		return r, false
	}
	ref, ok := must.NotFail(args.Get(0)).(string)
	if !ok || !strings.HasPrefix(ref, "$") || len(ref) < 2 || strings.ContainsAny(ref[1:], ".$\x00") {
		return r, false
	}
	return NumericQueryRange(ref[1:], op, must.NotFail(args.Get(1)))
}

// NumericQueryRange converts a BSON comparison to an equivalent integer
// interval. The caller handles arrays and non-integer values separately.
func NumericQueryRange(field, op string, value any) (ExpressionRange, bool) {
	var r ExpressionRange
	bound, integral, ok := types.NumericInt64Ceiling(value)
	if !ok {
		return r, false
	}
	r.Field = field
	r.Bound = bound
	switch op {
	case "$gt":
		r.Operator = ">"
		if !integral {
			r.Operator = ">="
		}
	case "$gte":
		r.Operator = ">="
	case "$lt":
		r.Operator = "<"
	case "$lte":
		r.Operator = "<="
		if !integral {
			r.Operator = "<"
		}
	default:
		return ExpressionRange{}, false
	}
	return r, true
}

// ProfileKeyFilter removes top-level conditions evaluated only by the
// handler, after the SQL candidate iterator. Never change the actual filter
// or remove a field condition that could narrow the storage read.
func ProfileKeyFilter(filter *types.Document) *types.Document {
	if filter.Len() == 0 || !(filter.Has("$expr") || filter.Has("$jsonSchema") || filter.Has("$where") || filter.Has("$comment")) {
		return filter
	}
	if _, dup := filter.DuplicateKey(); dup {
		return filter
	}
	result := types.MakeDocument(filter.Len())
	for _, field := range filter.Keys() {
		switch field {
		case "$expr", "$jsonSchema", "$where", "$comment":
			continue
		}
		value, _ := filter.Get(field)
		result.Set(field, value)
	}
	return result
}

// ProfileLookup returns a copy for key accounting only. The caller must
// establish that no extra field can discard a row before the handler.
func (p QueryParams) ProfileLookup(index IndexInfo, afterRead func(*types.Document) bool) QueryParams {
	if index.Name == DefaultIndexName || p.Filter.Len() == 0 || p.Filter.Len() == 1 && !p.Filter.Has("$and") {
		return p
	}
	extra := types.MakeDocument(0)
	lookup := profileIndexConditions(p.Filter, index, extra, afterRead)
	if lookup == nil {
		return p
	}
	if lookup.Len() > 0 && extra.Len() > 0 && afterRead(extra) {
		// Expose the indexed paths to storage's residual-filter check.
		// A repeated hash or prefix field cannot be flattened safely.
		if lookup.Has("$and") && slices.ContainsFunc(index.Key, func(k IndexKeyPair) bool { return k.Hashed }) {
			flat := types.MakeDocument(len(index.Key))
			if !collectLookupEqualities(lookup, flat, len(index.Key)) {
				return p
			}
			lookup = flat
		}
		p.Filter = lookup
		if p.PlanStats != nil {
			p.PlanStats.LookupFilter = lookup
		}
	}
	return p
}

// profileIndexConditions preserves separate bounds on the same indexed
// field. Check the other fields together as a flat conjunction so the
// backend also considers narrowing paths that only handle top-level fields.
// Check each repeated operand separately without overwriting the first.
func profileIndexConditions(filter *types.Document, index IndexInfo, extra *types.Document, afterRead func(*types.Document) bool) *types.Document {
	if _, dup := filter.DuplicateKey(); dup {
		return nil
	}
	filter = ProfileKeyFilter(filter)
	lookup := types.MakeDocument(filter.Len())
	for _, field := range filter.Keys() {
		value, _ := filter.Get(field)
		switch {
		case field == "$and":
			clauses, ok := value.(*types.Array)
			if !ok || clauses.Len() == 0 {
				return nil
			}
			keys := types.MakeArray(clauses.Len())
			for i := range clauses.Len() {
				branch, ok := must.NotFail(clauses.Get(i)).(*types.Document)
				if !ok {
					return nil
				}
				part := profileIndexConditions(branch, index, extra, afterRead)
				if part == nil {
					return nil
				}
				if part.Len() > 0 {
					keys.Append(part)
				}
			}
			if keys.Len() > 0 {
				lookup.Set(field, keys)
			}
		case strings.HasPrefix(field, "$"):
			return nil
		case slices.ContainsFunc(index.Key, func(k IndexKeyPair) bool { return k.Field == field }):
			lookup.Set(field, value)
		case extra.Has(field):
			if !afterRead(must.NotFail(types.NewDocument(field, value))) {
				return nil
			}
		default:
			extra.Set(field, value)
		}
	}
	return lookup
}

// SingleIDEquality excludes ranges, residual predicates and cursor bounds
// that could discard an index hit before the handler sees the candidate.
func (p *QueryParams) SingleIDEquality() bool {
	filter := ProfileKeyFilter(p.Filter)
	if filter.Len() != 1 || p.Min.Len() != 0 || p.Max.Len() != 0 || p.StartRecordID != 0 {
		return false
	}
	id, _ := filter.Get("_id")
	if predicate, ok := id.(*types.Document); ok && predicate.Len() == 1 {
		if values, _ := predicate.Get("$in"); values != nil {
			ids, ok := values.(*types.Array)
			if !ok || ids.Len() != 1 {
				return false
			}
			id, _ = ids.Get(0)
		} else {
			id, _ = predicate.Get("$eq")
		}
	}
	switch id.(type) {
	case string, types.ObjectID, int32, int64, bool:
		return true
	}
	return false
}

// KeyPerCandidateLookup checks a confirmed access path. Hashed indexes reject
// array paths, so even a hash collision produces exactly one key per row.
// SQL membership predicates return each hit once, even for repeated operands.
func (p *QueryParams) KeyPerCandidateLookup(index IndexInfo) bool {
	if index.Name == DefaultIndexName {
		if p.PlanStats != nil {
			p.PlanStats.HashPrefix = nil
		}
		return p.SingleIDEquality()
	}
	// Only explicit hints allow native SQL to search across missing
	// prefix fields. The caller must confirm the hash predicate ran.
	prefix, ok := p.hashPrefix(index, p.IndexHint != nil)
	if p.PlanStats != nil {
		p.PlanStats.HashPrefix = prefix
	}
	return ok
}

// AddIndex formats a registered index key pattern in storage plan order.
func (s *QueryPlanStats) AddIndex(index IndexInfo) {
	if len(index.Key) == 0 {
		return
	}
	s.SingleIndex = nil
	s.LookupFilter = nil
	if s.Summary == "" && index.Name != "" && index.Name != DefaultIndexName {
		s.SingleIndex = &index
	}
	var b strings.Builder
	b.WriteString("IXSCAN { ")
	for i, k := range index.Key {
		if i != 0 {
			b.WriteString(", ")
		}
		b.WriteString(k.Field)
		b.WriteString(": ")
		switch {
		case k.Hashed:
			b.WriteString(`"hashed"`)
		case k.Text:
			b.WriteString(`"text"`)
		case k.Plane2D:
			b.WriteString(`"2d"`)
		case k.Sphere2D:
			b.WriteString(`"2dsphere"`)
		case k.Descending:
			b.WriteString("-1")
		default:
			b.WriteString("1")
		}
	}
	b.WriteString(" }")
	if s.Summary != "" {
		s.Summary += ", "
	}
	s.Summary += b.String()
}

// QueryResult represents the results of Collection.Query method.
type QueryResult struct {
	// ExclusiveConnection means the iterator must close before a write
	// can acquire the database's only connection.
	ExclusiveConnection bool

	Iter types.DocumentsIterator

	// CollectionScanned is set for a measured read of an existing collection.
	CollectionScanned bool

	// TimeSeries is set for a time-series collection. Its documents are
	// addressed by RecordID because their _id values need not be unique.
	TimeSeries *TimeSeriesOptions

	// Ordered is set when the backend applied QueryParams.OrderBy, in this
	// sense: every document whose OrderBy fields are all simple values - missing,
	// null, a number (not NaN or an infinity), a string, an ObjectID, a bool or a
	// date - comes in MongoDB's order for them, with ties in storage order, and
	// every other document comes BEFORE all of those. So the handler may stream
	// the documents in order once the first one it keeps is simple, and must sort
	// as before when it is not (common.OrderedSortIterator).
	Ordered bool
}

// Query executes a query against the collection.
//
// If database or collection does not exist it returns empty iterator.
//
// The passed context should be used for canceling the initial query.
// It also can be used to close the returned iterator and free underlying resources,
// but doing so is not necessary - the handler will do that anyway.
//
// Filter may be ignored, or safely applied partially or entirely.
// Extra documents will be filtered out by the handler.
//
// Sort should have one of the following forms: nil, {}, {"$natural": int64(1)} or {"$natural": int64(-1)}.
// Other field names are not supported.
// If non-empty, it should be applied.
//
// Limit, if non-zero, should be applied.
func (cc *collectionContract) Query(ctx context.Context, params *QueryParams) (*QueryResult, error) {
	ctx, span := otel.Tracer("").Start(ctx, "Query")
	defer span.End()

	if params == nil {
		params = new(QueryParams)
	}

	if params.Sort.Len() != 0 {
		must.BeTrue(params.Sort.Len() == 1)
		sortValue := params.Sort.Map()["$natural"].(int64)

		if sortValue != -1 && sortValue != 1 {
			panic("sort value must be 1 (for ascending) or -1 (for descending)")
		}
	}

	res, err := cc.c.Query(ctx, params)
	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err)

	return res, err
}

// ExplainParams represents the parameters of Collection.Explain method.
type ExplainParams struct {
	// SparseFilter retains dotted predicates for membership proofs only.
	SparseFilter *types.Document
	IndexHint    any
	Min, Max     *types.Document
	Filter       *types.Document
	Sort         *types.Document
	Limit        int64
}

// ExplainResult represents the results of Collection.Explain method.
type ExplainResult struct {
	QueryPlanner   *types.Document
	FilterPushdown bool
	SortPushdown   bool
	LimitPushdown  bool
}

// Explain return a backend-specific execution plan for the given query.
//
// Database or collection may not exist; that's not an error, it still
// returns the ExplainResult with QueryPlanner.
//
// The ExplainResult's FilterPushdown field is set to true if the backend could have applied the requested filtering
// partially or completely (but safely in any case).
// If it wasn't possible to apply it safely at least partially, that field should be set to false.
//
// The ExplainResult's SortPushdown field is set to true if the backend could have applied the whole requested sorting.
// If it was possible to apply it only partially or not at all, that field should be set to false.
func (cc *collectionContract) Explain(ctx context.Context, params *ExplainParams) (*ExplainResult, error) {
	ctx, span := otel.Tracer("").Start(ctx, "Explain")
	defer span.End()

	if params == nil {
		params = new(ExplainParams)
	}

	if params.Sort.Len() != 0 {
		must.BeTrue(params.Sort.Len() == 1)
		sortValue := params.Sort.Map()["$natural"].(int64)

		if sortValue != -1 && sortValue != 1 {
			panic("sort value must be 1 (for ascending) or -1 (for descending)")
		}
	}

	res, err := cc.c.Explain(ctx, params)
	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err)

	return res, err
}

// ValidationRecheck checks a batch against the catalog in the write transaction.
// Internal writes without a handler validation snapshot leave it nil.
type ValidationRecheck func(context.Context, ValidationOptions, []*types.Document) error

// ProfileCollectionName is the capped collection used by the database profiler.
const ProfileCollectionName = "system.profile"

// OrderProfileRecords keeps record IDs increasing across process restarts
// and batches without changing the BSON timestamps visible to clients.
func OrderProfileRecords(docs []*types.Document, tail int64) error {
	for _, doc := range docs {
		if tail == math.MaxInt64 {
			return errors.New("profile record ID exhausted")
		}
		if doc.RecordID() <= tail {
			doc.SetRecordID(tail + 1)
		}
		tail = doc.RecordID()
	}
	return nil
}

// InsertAllParams represents the parameters of Collection.InsertAll method.
type InsertAllParams struct {
	// ProfileUUID identifies the capped collection selected by the profiler.
	ProfileUUID string
	Recheck     ValidationRecheck
	Docs        []*types.Document
}

// InsertAllResult represents the results of Collection.InsertAll method.
type InsertAllResult struct{}

// InsertAll inserts documents into the collection.
//
// The operation should be atomic.
// If some documents cannot be inserted, the operation should be rolled back,
// and the first encountered error should be returned.
//
// All documents are expected to be valid and include _id fields.
// They will be frozen.
//
// Missing namespaces are created automatically except for UUID-bound profile writes.
func (cc *collectionContract) InsertAll(ctx context.Context, params *InsertAllParams) (*InsertAllResult, error) {
	ctx, span := otel.Tracer("").Start(ctx, "InsertAll")
	defer span.End()

	now := time.Now()
	for _, doc := range params.Docs {
		doc.SetRecordID(types.NextTimestamp(now).Signed())
		doc.Freeze()
	}

	res, err := cc.c.InsertAll(ctx, params)
	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err, ErrorCodeInsertDuplicateID, ErrorCodeCollectionDoesNotExist)

	return res, err
}

// UpdateAllParams represents the parameters of Collection.Update method.
type UpdateAllParams struct {
	// SearchIndexRevision guards catalog changes against concurrent publication
	// using the public ID until the first revision. Empty for ordinary writes.
	SearchIndexRevision string
	Recheck             ValidationRecheck
	Docs                []*types.Document
	// OriginalIDs optionally supplies the stored identifiers in Docs order.
	// Use it when the resulting BSON encoding of an identifier changes.
	OriginalIDs []any
	Replacement bool
	UpdatePaths UpdateJournalPaths // Modifier intent for change stream deltas.
}

// LookupID returns the identifier of the stored row to update.
func (p *UpdateAllParams) LookupID(i int) any {
	if p.OriginalIDs != nil {
		return p.OriginalIDs[i]
	}
	return must.NotFail(p.Docs[i].Get("_id"))
}

// UpdateAllResult represents the results of Collection.Update method.
type UpdateAllResult struct {
	Updated int32
}

// UpdateAll updates documents in collection.
//
// The operation should be atomic.
// If some documents cannot be updated, the operation should be rolled back,
// and the first encountered error should be returned.
//
// All documents are expected to be valid and include _id fields.
// They will be frozen.
//
// Database or collection may not exist; that's not an error.
func (cc *collectionContract) UpdateAll(ctx context.Context, params *UpdateAllParams) (*UpdateAllResult, error) {
	ctx, span := otel.Tracer("").Start(ctx, "UpdateAll")
	defer span.End()

	for _, doc := range params.Docs {
		doc.Freeze()
	}

	res, err := cc.c.UpdateAll(ctx, params)
	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err, ErrorCodeInsertDuplicateID)

	return res, err
}

// DeleteAllParams represents the parameters of Collection.Delete method.
type DeleteAllParams struct {
	// SearchIndexRevision guards catalog changes against concurrent publication
	// using the public ID until the first revision. Empty for ordinary writes.
	SearchIndexRevision string
	// ProfileUUID identifies the capped collection selected by the profiler.
	ProfileUUID string
	// TTLIndex is the index whose expiration settings selected these documents.
	TTLIndex *IndexInfo
	// TTLMatch reevaluates expiration against the current document on backends
	// that support checking it atomically with deletion.
	TTLMatch  func(*types.Document) (bool, error)
	IDs       []any
	RecordIDs []int64
}

// DeleteAllResult represents the results of Collection.Delete method.
type DeleteAllResult struct {
	Deleted int32
	// DeletedIDs is populated when the backend rechecks TTL candidates.
	DeletedIDs []any
}

// DeleteAll deletes documents in collection.
//
// Passed IDs may contain duplicates or point to non-existing documents.
//
// The operation should be atomic.
// If some documents cannot be deleted, the operation should be rolled back,
// and the first encountered error should be returned.
//
// Database or collection may not exist; that's not an error.
func (cc *collectionContract) DeleteAll(ctx context.Context, params *DeleteAllParams) (*DeleteAllResult, error) {
	ctx, span := otel.Tracer("").Start(ctx, "DeleteAll")
	defer span.End()

	must.BeTrue((params.IDs == nil) != (params.RecordIDs == nil))

	res, err := cc.c.DeleteAll(ctx, params)
	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err)

	return res, err
}

// CollectionStatsParams represents the parameters of Collection.Stats method.
type CollectionStatsParams struct {
	Refresh bool
}

// CollectionStatsResult represents the results of Collection.Stats method.
type CollectionStatsResult struct {
	CountDocuments  int64
	SizeTotal       int64
	SizeIndexes     int64
	SizeCollection  int64
	SizeFreeStorage int64
	IndexSizes      []IndexSize
	TimeSeries      *TimeSeriesBucketStats
}

// TimeSeriesBucketStats describes the bucket catalog for a time-series collection.
type TimeSeriesBucketStats struct {
	Active                         int64
	Count                          int64
	AverageSize                    int64
	Inserts                        int64
	Updates                        int64
	MeasurementsCommitted          int64
	ClosedDueToCount               int64
	ClosedDueToSchema              int64
	ClosedDueToSize                int64
	ArchivedDueToMemoryThreshold   int64
	ClosedDueToMemoryThreshold     int64
	ClosedDueToCachePressure       int64
	ClosedDueToTimeForward         int64
	Reopened                       int64
	ArchivedDueToTimeBackward      int64
	ClosedDueToReopening           int64
	Fetched                        int64
	Queried                        int64
	QueriesFailed                  int64
	OpenedDueToMetadata            int64
	KeptOpenDueToLargeMeasurements int64
	ConvertedToUnsorted            int64
}

// CountAllParams represents the parameters of Collection.CountAll method.
type CountAllParams struct{}

// CountAllResult represents the results of Collection.CountAll method.
type CountAllResult struct {
	Count int64
}

// CountAll returns the EXACT number of documents in the collection, counted by
// the database itself (SELECT COUNT(*)) - unlike Stats, whose count may be an
// estimate. A count with an empty filter used to fetch and decode every
// document to count them.
//
// A collection or database that does not exist has no documents.
func (cc *collectionContract) CountAll(ctx context.Context, params *CountAllParams) (*CountAllResult, error) {
	ctx, span := otel.Tracer("").Start(ctx, "CollectionCountAll")
	defer span.End()

	res, err := cc.c.CountAll(ctx, params)
	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err)

	return res, err
}

// IndexSize represents the name and the size of an index.
type IndexSize struct {
	Name string
	Size int64
}

// Stats returns statistic estimations about the collection.
// All returned values are not exact, but might be more accurate when Stats is called with `Refresh: true`.
//
// The errors for non-existing database and non-existing collection are the same.
func (cc *collectionContract) Stats(ctx context.Context, params *CollectionStatsParams) (*CollectionStatsResult, error) {
	ctx, span := otel.Tracer("").Start(ctx, "CollectionStats")
	defer span.End()

	res, err := cc.c.Stats(ctx, params)
	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err, ErrorCodeCollectionDoesNotExist)

	return res, err
}

// CompactParams represents the parameters of Collection.Compact method.
type CompactParams struct {
	Full bool
}

// CompactResult represents the results of Collection.Compact method.
type CompactResult struct{}

// Compact reduces the disk space collection takes (by defragmenting, removing dead rows, etc)
// and refreshes its statistics.
//
// If full is true, the operation should try to reduce the disk space as much as possible,
// even if collection or the whole database will be locked for some time.
func (cc *collectionContract) Compact(ctx context.Context, params *CompactParams) (*CompactResult, error) {
	ctx, span := otel.Tracer("").Start(ctx, "Compact")
	defer span.End()

	res, err := cc.c.Compact(ctx, params)
	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err, ErrorCodeDatabaseDoesNotExist, ErrorCodeCollectionDoesNotExist)

	return res, err
}

// ListIndexesParams represents the parameters of Collection.ListIndexes method.
type ListIndexesParams struct {
	// CatalogOrder requests the creation sequence for index scan planning.
	CatalogOrder bool
	// GeoHistory requests multikey history for geospatial planning.
	GeoHistory bool
}

// ListIndexesResult represents the results of Collection.ListIndexes method.
type ListIndexesResult struct {
	Validation ValidationOptions
	Indexes    []IndexInfo
	// TextIndexMetadata indicates that the catalog preserves text-index definitions.
	TextIndexMetadata bool
}

// IndexInfo represents information about a single index.
type IndexInfo struct {
	// CatalogOrder records the creation sequence for index scan planning.
	CatalogOrder int64 `json:",omitempty"`
	// GeoPrefixMultikey records array history for a leading ordinary key before a 2dsphere key.
	GeoPrefixMultikey bool
	Name              string
	Key               []IndexKeyPair
	// ExpireAfterSeconds, when non-nil, marks this as a TTL index; documents whose
	// indexed date field is older than this many seconds are removed by the background reaper.
	ExpireAfterSeconds  *int32
	Unique              bool
	PrepareUnique       bool
	ConvertedUnique     bool   `json:",omitempty"`
	CollationKeyVersion string `json:",omitempty"`
	PartialKeys         bool   `json:",omitempty"` // Shared SQL stores complete tuples for this partial index.
	Sparse              bool
	// TextOptions, when non-nil, marks this as a text index and carries its options.
	TextOptions *TextIndexOptions
	// Hidden marks an index excluded from planning on backends supporting visibility.
	Hidden bool
	// Collation, when non-nil, is the raw collation document supplied at index creation.
	// FerretDB stores and reports it through listIndexes but does not apply the collation.
	Collation *types.Document
	// PartialFilterExpression, when non-nil, is the raw partial filter document supplied at
	// index creation. FerretDB stores and reports it but does not filter the index by it.
	PartialFilterExpression *types.Document
	// Sphere2DIndexVersion, when non-zero, is the 2dsphereIndexVersion option of a 2dsphere index.
	Sphere2DIndexVersion int32
	SphereLevels         SphereLevels
	// Plane2DOptions stores configurable bounds and geohash precision for a 2d index.
	Plane2DOptions Plane2DOptions
}

// Plane2DOptions describes a planar index. A zero value represents an older
// index whose metadata did not carry options.
type Plane2DOptions struct {
	Min  float64 `json:"min"`
	Max  float64 `json:"max"`
	Bits int32   `json:"bits"`
}

// WithDefaults returns the default options for older planar index metadata.
func (o Plane2DOptions) WithDefaults() Plane2DOptions {
	if o.Bits == 0 {
		return Plane2DOptions{Min: -180, Max: 180, Bits: 26}
	}
	return o
}

// Contains reports whether both coordinates fall within the planar bounds.
func (o Plane2DOptions) Contains(x, y float64) bool {
	return x >= o.Min && x <= o.Max && y >= o.Min && y <= o.Max
}

// TextIndexOptions holds the options of a MongoDB text index. FerretDB stores these
// so the index round-trips through listIndexes, but does not build a real inverted index.
type TextIndexOptions struct {
	Weights          map[string]int32
	DefaultLanguage  string
	LanguageOverride string
	TextIndexVersion int32
}

// IndexKeyPair consists of a field name and a sort order that are part of the index.
type IndexKeyPair struct {
	// Hashed marks a key specified as "hashed".
	Hashed     bool `json:",omitempty"`
	Field      string
	Descending bool
	// Text marks this key as a text index field (its requested value was "text").
	Text bool
	// Sphere2D marks this key as a 2dsphere index field (its requested value was "2dsphere").
	Sphere2D bool
	// Plane2D marks this key as a planar 2d index field.
	Plane2D bool
}

// ListIndexes returns a list of collection indexes.
//
// The errors for non-existing database and non-existing collection are the same.
func (cc *collectionContract) ListIndexes(ctx context.Context, params *ListIndexesParams) (*ListIndexesResult, error) {
	ctx, span := otel.Tracer("").Start(ctx, "ListIndexes")
	defer span.End()

	res, err := cc.c.ListIndexes(ctx, params)
	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err, ErrorCodeCollectionDoesNotExist)

	if res != nil && len(res.Indexes) > 0 {
		must.BeTrue(slices.IsSortedFunc(res.Indexes, func(a, b IndexInfo) int {
			return cmp.Compare(a.Name, b.Name)
		}))
	}

	return res, err
}

// CreateIndexesParams represents the parameters of Collection.CreateIndexes method.
type CreateIndexesParams struct {
	Indexes []IndexInfo
}

// CreateIndexesResult represents the results of Collection.CreateIndexes method.
type CreateIndexesResult struct{}

// CreateIndexes creates indexes for the collection.
//
// The operation should be atomic.
// If some indexes cannot be created, the operation should be rolled back,
// and the first encountered error should be returned.
//
// Database or collection may not exist; that's not an error.
func (cc *collectionContract) CreateIndexes(ctx context.Context, params *CreateIndexesParams) (*CreateIndexesResult, error) {
	ctx, span := otel.Tracer("").Start(ctx, "CreateIndexes")
	defer span.End()

	res, err := cc.c.CreateIndexes(ctx, params)
	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err)

	return res, err
}

// DropIndexesParams represents the parameters of Collection.DropIndexes method.
type DropIndexesParams struct {
	Indexes []string
}

// DropIndexesResult represents the results of Collection.DropIndexes method.
type DropIndexesResult struct{}

// DropIndexes drops indexes for the collection.
//
// The operation should be atomic.
// If some indexes cannot be dropped, the operation should be rolled back,
// and the first encountered error should be returned.
//
// Database or collection may not exist; that's not an error.
func (cc *collectionContract) DropIndexes(ctx context.Context, params *DropIndexesParams) (*DropIndexesResult, error) {
	ctx, span := otel.Tracer("").Start(ctx, "DropIndexes")
	defer span.End()

	res, err := cc.c.DropIndexes(ctx, params)
	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err)

	return res, err
}

// check interfaces
var (
	_ Collection = (*collectionContract)(nil)
)

// SphereLevels distinguishes an explicit level zero from a default.
type SphereLevels struct {
	Coarsest, Finest       int32
	HasCoarsest, HasFinest bool
}

// Resolve applies the defaults for this spherical index version.
func (l SphereLevels) Resolve(version int32) (int, int) {
	lo, hi := 2, 16
	if version == 1 || version == 2 {
		lo, hi = 7, 14
	}
	if l.HasCoarsest {
		lo = int(l.Coarsest)
	}
	if l.HasFinest {
		hi = int(l.Finest)
	}
	return lo, hi
}

// AppendTo preserves only explicitly supplied options in catalog documents.
func (l SphereLevels) AppendTo(doc *types.Document) {
	if l.HasCoarsest {
		doc.Set("coarsestIndexedLevel", l.Coarsest)
	}
	if l.HasFinest {
		doc.Set("finestIndexedLevel", l.Finest)
	}
}

// ReadSphereLevels decodes validated catalog settings.
func ReadSphereLevels(doc *types.Document) SphereLevels {
	lo, _ := doc.Get("coarsestIndexedLevel")
	hi, _ := doc.Get("finestIndexedLevel")
	var l SphereLevels
	l.Coarsest, l.HasCoarsest = lo.(int32)
	l.Finest, l.HasFinest = hi.(int32)
	return l
}
