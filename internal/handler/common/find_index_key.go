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
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type indexProjectionKey struct{}

// IndexProjection carries the same key predicate through ordering and projection.
type IndexProjection struct {
	keys       []backends.IndexKeyPair
	spatial    bool
	bounds     *indexbounds.Bounds
	reverse    bool
	matches    indexbounds.KeyPredicate
	branches   []projectionBranch
	candidates [][]projectionBranch
	competing  []projectionBranch
	// The winning scan also identifies the key for a later projection.
	seen       indexUnionStore
	recordKeys func(int, error)
}

type projectionBranch struct {
	field, name string
	indexOrder  int64
	filter      *types.Document
	plan        *IndexProjection
}

// ProjectionCollation returns an index encoder and whether its locale matches the query.
type ProjectionCollation func(*types.Document) (func(any) any, bool, error)

// PlanIndexProjection chooses a visible ordinary index for key requests.
// Explicit hints retain priority and are validated by the backend.
func PlanIndexProjection(ctx context.Context, coll backends.Collection, p *FindParams, locale ProjectionCollation) (*IndexProjection, error) {
	if !p.ReturnKey && p.Projection.Len() == 0 {
		return nil, nil
	}
	if p.NaturalDirection != 0 || p.Tailable || FilterHasText(p.Filter) {
		return nil, nil
	}
	if !p.ReturnKey {
		fields, err := flattenProjection(nil, "", p.Projection)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(fields, func(f projectionField) bool {
			d, ok := f.value.(*types.Document)
			return ok && d.Len() == 1 && d.Has(projectionMeta) && must.NotFail(d.Get(projectionMeta)) == metaIndexKey
		}) {
			return nil, nil
		}
	}
	if p.Hint == nil && (p.Min.Len() != 0 || p.Max.Len() != 0 || p.Filter.Len() == 0 && p.Sort.Len() == 0) {
		return nil, nil
	}
	// Let normal command validation report duplicate fields before using Get.
	for _, d := range []*types.Document{p.Sort, p.Filter, p.Min, p.Max} {
		if d != nil {
			if _, duplicate := d.DuplicateKey(); duplicate {
				return nil, nil
			}
		}
	}
	list, err := coll.ListIndexes(ctx, &backends.ListIndexesParams{CatalogOrder: true})
	if err != nil {
		return nil, err
	}
	if plan, err := spatialProjection(p, list.Indexes); err != nil || plan != nil {
		return plan, err
	}
	plan, err := singleIndexProjection(p, list.Indexes, locale)
	if err != nil || plan != nil || p.Hint != nil {
		return plan, err
	}
	for _, branches := range conjunctiveUnions(p.Filter, nil) {
		candidate, err := planUnion(p, list.Indexes, branches)
		if err != nil {
			return nil, err
		}
		if candidate == nil {
			continue
		}
		if plan == nil {
			plan = candidate
			continue
		}
		plan.candidates = append(plan.candidates, candidate.branches)
	}
	return plan, nil
}

// Only descend through conjunctions. An optional nested union cannot
// supply every document matching the outer filter.
func conjunctiveUnions(filter *types.Document, out []*types.Array) []*types.Array {
	if filter == nil {
		return out
	}
	if _, dup := filter.DuplicateKey(); dup {
		return out
	}
	if v, err := filter.Get("$or"); err == nil {
		if branches, ok := v.(*types.Array); ok && branches.Len() > 0 {
			out = append(out, branches)
		}
	}
	v, _ := filter.Get("$and")
	if children, ok := v.(*types.Array); ok {
		for i := 0; i < children.Len(); i++ {
			child, _ := must.NotFail(children.Get(i)).(*types.Document)
			out = conjunctiveUnions(child, out)
		}
	}
	return out
}

func planUnion(p *FindParams, indexes []backends.IndexInfo, branches *types.Array) (*IndexProjection, error) {
	union := &IndexProjection{seen: indexUnionStore{limit: indexUnionMemoryLimit}}
	filters, ok := unionFilters(branches, nil)
	if !ok {
		return nil, nil
	}
	for _, branch := range filters {
		child := *p
		child.Filter = branch
		child.Sort = nil
		child.ReturnKey = true
		scan, err := singleIndexProjection(&child, indexes, nil)
		if err != nil || scan == nil {
			return nil, err
		}
		name := child.Hint.(string)
		order := slices.IndexFunc(indexes, func(idx backends.IndexInfo) bool { return idx.Name == name })
		union.branches = append(union.branches, projectionBranch{indexOrder: indexes[order].CatalogOrder, field: branch.Command(), name: name, filter: branch, plan: scan})
	}
	// A document matching several scans gets its key from the first
	// catalog index. Preserve query order for scans of the same index.
	slices.SortStableFunc(union.branches, func(a, b projectionBranch) int {
		if a.indexOrder == 0 && b.indexOrder == 0 {
			return strings.Compare(a.field, b.field)
		}
		return cmp.Compare(a.indexOrder, b.indexOrder)
	})
	return union, nil
}

// unionFilters flattens nested disjunctions without distributing $and
// over $or. The original filter still runs after duplicate removal.
func unionFilters(branches *types.Array, out []*types.Document) ([]*types.Document, bool) {
	for i := 0; i < branches.Len(); i++ {
		branch, ok := must.NotFail(branches.Get(i)).(*types.Document)
		if !ok || branch.Len() == 0 {
			return nil, false
		}
		if _, dup := branch.DuplicateKey(); dup {
			return nil, false
		}
		if branch.Len() == 1 && branch.Has("$or") {
			inner, ok := must.NotFail(branch.Get("$or")).(*types.Array)
			if !ok || inner.Len() == 0 {
				return nil, false
			}
			out, ok = unionFilters(inner, out)
			if !ok {
				return nil, false
			}
			continue
		}
		for _, field := range branch.Keys() {
			if strings.HasPrefix(field, "$") && field != "$and" {
				return nil, false
			}
		}
		out = append(out, branch)
	}
	return out, true
}

// projectionPrefix describes consecutive bounds usable from the start
// of an index. Only equality bounds let a scan skip directly to a sort suffix.
func projectionPrefix(filter *types.Document, keys []backends.IndexKeyPair) (equal, bound int) {
	for _, key := range keys {
		v, scope := keyCondition(filter, key.Field)
		if v == nil {
			if indexKeyAlternatives(filter, key.Field) != nil {
				bound++
			}
			break
		}
		bound++
		if scope.clause != nil {
			break
		}
		switch value := v.(type) {
		case *types.Array, types.Regex:
			return
		case *types.Document:
			if value.Len() > 0 && strings.HasPrefix(value.Command(), "$") && !(value.Len() == 1 && value.Has("$eq")) {
				return
			}
		}
		equal++
	}
	return
}

type projectionRank struct {
	priority, equal, bound int
	ordered                bool
}

func (r projectionRank) betterThan(best projectionRank, idx, selected *backends.IndexInfo) bool {
	if r.priority != best.priority {
		return r.priority > best.priority
	}
	if selected == nil || r.priority != 2 || idx.Key[0].Field != selected.Key[0].Field {
		return false
	}
	return r.betterPrefix(best, idx, selected)
}

func (r projectionRank) betterPrefix(best projectionRank, idx, selected *backends.IndexInfo) bool {
	if r.equal != best.equal {
		return r.equal > best.equal
	}
	if r.ordered != best.ordered {
		return r.ordered
	}
	if r.bound != best.bound {
		return r.bound > best.bound
	}
	if len(idx.Key) != len(selected.Key) {
		return len(idx.Key) < len(selected.Key)
	}
	return idx.CatalogOrder < selected.CatalogOrder
}

func singleIndexProjection(p *FindParams, indexes []backends.IndexInfo, locale ProjectionCollation) (*IndexProjection, error) {
	var selected *backends.IndexInfo
	var reverse bool
	var best projectionRank
	type choice struct {
		idx     *backends.IndexInfo
		reverse bool
	}
	var peers []choice
	for i := range indexes {
		idx := &indexes[i]
		if idx.Hidden || len(idx.Key) == 0 || slices.ContainsFunc(idx.Key, func(k backends.IndexKeyPair) bool { return k.Text || k.Sphere2D || k.Plane2D }) {
			continue
		}
		pattern := types.MakeDocument(len(idx.Key))
		for _, k := range idx.Key {
			switch {
			case k.Hashed:
				pattern.Set(k.Field, "hashed")
			case k.Descending:
				pattern.Set(k.Field, int32(-1))
			default:
				pattern.Set(k.Field, int32(1))
			}
		}
		backwards, ordered := indexSortDirection(idx.Key, p.Sort)
		equal, bound := projectionPrefix(p.Filter, idx.Key)
		if !ordered && p.Sort.Len() > 0 {
			for j := 1; j <= equal && j < len(idx.Key); j++ {
				if idx.Key[j].Field == p.Sort.Command() {
					backwards, ordered = indexSortDirection(idx.Key[j:], p.Sort)
					break
				}
			}
		}
		rank := 0
		switch hint := p.Hint.(type) {
		case string:
			if idx.Name == hint {
				rank = 4
			}
		case *types.Document:
			if types.CompareForAggregation(pattern, hint) == types.Equal {
				rank = 4
			}
		case nil:
			if idx.Sparse || idx.PartialFilterExpression != nil || idx.Collation != nil || idx.Key[0].Hashed {
				continue
			}
			if ordered {
				rank = 1
			}
			if bound > 0 {
				rank = 2
				if idx.Name == backends.DefaultIndexName {
					if !p.ReturnKey && p.Filter.Has("_id") && p.Filter.Len() == 1 && p.Sort.Len() == 0 {
						if _, complex := must.NotFail(p.Filter.Get("_id")).(*types.Document); !complex {
							return nil, nil
						}
					}
					rank = 3
				}
			}
		}
		candidate := projectionRank{priority: rank, equal: equal, bound: bound, ordered: ordered}
		better := candidate.betterThan(best, idx, selected)
		if candidate == best && rank == 2 && equal >= 1 && idx.Key[0].Field == selected.Key[0].Field {
			if better {
				peers = append(peers, choice{selected, reverse})
			} else {
				peers = append(peers, choice{idx, backwards && ordered})
			}
		} else if better {
			peers = nil
		}
		if better {
			best, selected, reverse = candidate, idx, backwards && ordered
		}
	}
	if selected == nil {
		return nil, nil
	}
	if p.Hint == nil {
		p.Hint = selected.Name
	}
	if len(peers) == 0 {
		return projectionScan(selected, p, reverse, locale)
	}
	var competing []projectionBranch
	// Even identical equality prefixes may expand different array suffixes.
	// Prefer the shortest index and catalog order for tied scores.
	peers = append(peers, choice{selected, reverse})
	slices.SortStableFunc(peers, func(a, b choice) int {
		if d := cmp.Compare(len(a.idx.Key), len(b.idx.Key)); d != 0 {
			return d
		}
		return cmp.Compare(a.idx.CatalogOrder, b.idx.CatalogOrder)
	})
	for i, peer := range peers {
		if slices.ContainsFunc(peers[:i], func(other choice) bool { return slices.Equal(other.idx.Key, peer.idx.Key[:len(other.idx.Key)]) }) {
			continue
		}
		prefix := types.MakeDocument(best.equal)
		for _, k := range peer.idx.Key[:best.equal] {
			prefix.Set(k.Field, indexCondition(p.Filter, k.Field))
		}
		scan, err := projectionScan(peer.idx, p, peer.reverse, nil)
		if err != nil {
			return nil, err
		}
		competing = append(competing, projectionBranch{name: peer.idx.Name, filter: prefix, plan: scan})
	}
	if len(competing) == 1 {
		return competing[0].plan, nil
	}
	return &IndexProjection{competing: competing}, nil
}

func projectionScan(selected *backends.IndexInfo, p *FindParams, reverse bool, locale ProjectionCollation) (*IndexProjection, error) {
	var transform func(any) any
	var comparisons *FindParams
	var mismatch bool
	if locale != nil && (p.Collation != nil || selected.Collation.Len() != 0) {
		encode, compatible, err := locale(selected.Collation)
		if err != nil {
			return nil, err
		}
		transform, comparisons, mismatch = encode, p, !compatible
	}
	bounds, err := indexbounds.NewWithTransform(selected.Key, p.Min, p.Max, true, transform)
	if err != nil {
		return nil, err
	}
	plan := &IndexProjection{keys: selected.Key, bounds: bounds, reverse: reverse}
	if p.Min.Len() == 0 && p.Max.Len() == 0 {
		plan.matches = projectionPredicate(selected.Key, p.Filter, comparisons, mismatch)
	}
	return plan, nil
}

// indexCondition finds conjunctive bounds without treating alternatives
// in an $or as mandatory conditions.
func indexCondition(filter *types.Document, field string) any {
	if filter == nil {
		return nil
	}
	if _, dup := filter.DuplicateKey(); dup {
		return nil
	}
	if v, err := filter.Get(field); err == nil {
		return v
	}
	v, _ := filter.Get("$and")
	if branches, ok := v.(*types.Array); ok {
		for i := 0; i < branches.Len(); i++ {
			branch, _ := must.NotFail(branches.Get(i)).(*types.Document)
			if v := indexCondition(branch, field); v != nil {
				return v
			}
		}
	}
	return nil
}

// elementScope identifies the outermost $elemMatch for index bounds. Separate clauses
// on the same path can match different elements.
type elementScope struct {
	path   string
	clause *types.Document
	nested bool
}

// keyCondition returns a field bound and its enclosing element scope.
func keyCondition(filter *types.Document, field string) (any, elementScope) {
	if v := indexCondition(filter, field); v != nil {
		if expr, ok := v.(*types.Document); ok {
			if elem := indexCondition(expr, "$elemMatch"); elem != nil {
				return elem, elementScope{path: field, clause: expr}
			}
		}
		return v, elementScope{}
	}
	for prefix := field; ; {
		i := strings.LastIndexByte(prefix, '.')
		if i < 0 {
			break
		}
		prefix = prefix[:i]
		outer, _ := indexCondition(filter, prefix).(*types.Document)
		elem, _ := indexCondition(outer, "$elemMatch").(*types.Document)
		if elem != nil {
			if v, scope := keyCondition(elem, field[i+1:]); v != nil {
				return v, elementScope{path: prefix, clause: outer, nested: scope.clause != nil}
			}
		}
	}
	return nil, elementScope{}
}

// indexKeyAlternatives describes a union of intervals on one field. An unbounded
// branch or a compound branch needs a different plan, not a union of
// independently chosen values for each component.
func indexKeyAlternatives(filter *types.Document, field string) *types.Document {
	for _, branches := range conjunctiveUnions(filter, nil) {
		if tests := sameFieldAlternatives(branches, field); tests != nil {
			return tests
		}
	}
	return nil
}

func sameFieldAlternatives(branches *types.Array, field string) *types.Document {
	tests := types.MakeArray(branches.Len())
	for i := 0; i < branches.Len(); i++ {
		branch, _ := must.NotFail(branches.Get(i)).(*types.Document)
		if branch.Len() != 1 || !branch.Has(field) {
			return nil
		}
		tests.Append(must.NotFail(types.NewDocument("v", must.NotFail(branch.Get(field)))))
	}
	return must.NotFail(types.NewDocument("$or", tests))
}

// A shared object match can constrain different children, but not two
// fields below another array. Nested matches still filter the document.
type boundScopes map[string][]boundField
type boundField struct {
	child string
	scope elementScope
}

func (scope elementScope) child(field string) string {
	child, _, _ := strings.Cut(strings.TrimPrefix(field, scope.path+"."), ".")
	return child
}

func (seen boundScopes) add(field string, scope elementScope) bool {
	root, _, _ := strings.Cut(field, ".")
	child := scope.child(field)
	for _, prior := range seen[root] {
		if scope.clause == nil || scope.nested || prior.scope != scope || prior.child == child {
			return false
		}
	}
	seen[root] = append(seen[root], boundField{child, scope})
	return true
}

// Compound bounds on siblings of a multikey path require a shared
// $elemMatch. Otherwise separate array elements may satisfy the filter.
func indexPredicate(keys []backends.IndexKeyPair, filter *types.Document) func([]any) bool {
	return projectionPredicate(keys, filter, nil, false).For(nil)
}

func projectionPredicate(keys []backends.IndexKeyPair, filter *types.Document, p *FindParams, mismatch bool) indexbounds.KeyPredicate {
	type splitRange struct {
		pos   int
		path  []string
		depth int
		test  *types.Document
	}
	var ranges []splitRange
	var tests []*types.Document
	roots := make(boundScopes)
	for _, key := range keys {
		v, scope := keyCondition(filter, key.Field)
		if !roots.add(key.Field, scope) {
			tests = append(tests, nil)
			continue
		}
		if v == nil {
			if union := indexKeyAlternatives(filter, key.Field); union != nil {
				tests = append(tests, union)
			}
			break
		}
		// A dotted condition inside an object match may cross a second
		// array. Only split its endpoints if that array actually exists.
		if expr, ok := v.(*types.Document); ok && scope.clause != nil && !scope.nested && key.Field != scope.path && expr.Len() == 2 && profileRangeExpression(expr) {
			pos := len(tests)
			ops := []string{"$lt", "$lte"}
			// Prefer a forward lower-bound seek when the next component
			// constrains a different child of the same outer element.
			if pos == 0 && !key.Descending && len(keys) > 1 {
				next, other := keyCondition(filter, keys[1].Field)
				if next != nil && other == scope && scope.child(keys[1].Field) != scope.child(key.Field) {
					ops = []string{"$gt", "$gte"}
				}
			}
			for _, op := range ops {
				if value := indexCondition(expr, op); value != nil {
					test := must.NotFail(types.NewDocument("v", must.NotFail(types.NewDocument(op, value))))
					ranges = append(ranges, splitRange{pos, strings.Split(key.Field, "."), strings.Count(scope.path, ".") + 1, test})
					break
				}
			}
		}
		if expr, ok := v.(*types.Document); ok && expr.Len() > 1 && (scope.clause == nil || (scope.nested && profileRangeExpression(expr))) {
			// Separate elements can satisfy unscoped bounds. MongoDB also
			// scans one endpoint for nested object matches, even though
			// the document filter checks both on the same inner element.
			for _, op := range []string{"$lt", "$lte"} {
				if upper := indexCondition(expr, op); upper != nil {
					v = must.NotFail(types.NewDocument(op, upper))
					break
				}
			}
		}
		tests = append(tests, must.NotFail(types.NewDocument("v", v)))
	}
	var checks []func(string) bool
	if p != nil {
		checks = make([]func(string) bool, len(tests))
		for i, test := range tests {
			if test == nil || !FilterUsesStringComparison(test) {
				continue
			}
			if !mismatch && p.comparisonKey != nil {
				v, _ := test.Get("v")
				checks[i], _ = p.localeIndexCondition(v)
			}
			if checks[i] == nil {
				tests = tests[:i]
				break
			}
		}
	}
	if len(tests) == 0 {
		return nil
	}
	compile := func(tests []*types.Document, checks []func(string) bool) func([]any) bool {
		return func(values []any) bool {
			if len(values) < len(tests) {
				return false
			}
			for i, test := range tests {
				if test == nil {
					continue
				}
				if checks != nil && checks[i] != nil {
					text, ok := values[i].(string)
					if !ok || !checks[i](text) {
						return false
					}
					continue
				}
				ok, err := FilterDocument(must.NotFail(types.NewDocument("v", values[i])), test)
				if err != nil || !ok {
					return false
				}
			}
			return true
		}
	}
	normal := compile(tests, checks)
	return func(doc *types.Document) func([]any) bool {
		var selected []*types.Document
		var locale []func(string) bool
		for _, r := range ranges {
			if r.pos >= len(tests) || !arrayBelowScope(doc, r.path, r.depth) {
				continue
			}
			if selected == nil {
				selected = slices.Clone(tests)
				locale = slices.Clone(checks)
			}
			selected[r.pos] = r.test
			if locale != nil && locale[r.pos] != nil {
				v, _ := r.test.Get("v")
				locale[r.pos], _ = p.localeIndexCondition(v)
			}
		}
		if selected == nil {
			return normal
		}
		return compile(selected, locale)
	}
}

// Arrays up to and including the matched path belong to the outer
// object match. Only a further array can separate the range endpoints.
func arrayBelowScope(value any, path []string, depth int) bool {
	switch v := value.(type) {
	case *types.Array:
		if depth < 0 {
			return true
		}
		for i := 0; i < v.Len(); i++ {
			item, _ := v.Get(i)
			if arrayBelowScope(item, path, depth) {
				return true
			}
		}
	case *types.Document:
		if v != nil && len(path) > 0 {
			child, _ := v.Get(path[0])
			return arrayBelowScope(child, path[1:], depth-1)
		}
	}
	return false
}

func indexSortDirection(keys []backends.IndexKeyPair, sort *types.Document) (bool, bool) {
	if sort.Len() == 0 || sort.Len() > len(keys) {
		return false, false
	}
	reverse := false
	for i, field := range sort.Keys() {
		if keys[i].Field != field || keys[i].Hashed {
			return false, false
		}
		v := must.NotFail(sort.Get(field))
		switch v.(type) {
		case int32, int64, float64:
		default:
			return false, false
		}
		rev := (types.Compare(v, int32(0)) < 0) != keys[i].Descending
		if i > 0 && rev != reverse {
			return false, false
		}
		reverse = rev
	}
	return reverse, true
}

// projectionIdentity preserves BSON types and embedded document order.
// Ordinary SQL collections need not have distinct storage record IDs.
func projectionIdentity(doc *types.Document) (string, error) {
	id, err := doc.Get("_id")
	if err != nil {
		return "", err
	}
	wire, err := bson.FromDocument(must.NotFail(types.NewDocument("_id", id)))
	if err != nil {
		return "", err
	}
	raw, err := wire.Encode()
	return string(raw), err
}

// trialScores estimates branch work from one bounded sample shared by
// all candidate unions. Count overlap twice because each scan visits it.
// The sample never supplies results or limits the actual cursor.
func trialScores(ctx context.Context, coll backends.Collection, qp *backends.QueryParams, groups [][]projectionBranch) ([]int, error) {
	// End the trial after a batch of shared matches. Unrelated rows
	// count only toward the work cap, so sparse matches can still inform it.
	const maxCandidates = 10000
	const targetMatches = 101
	shared := 0
	scores := make([]int, len(groups))
	res, err := coll.Query(ctx, &backends.QueryParams{Limit: maxCandidates, Operation: qp.Operation, MatchCollectionUUID: qp.MatchCollectionUUID})
	if err != nil {
		return nil, err
	}
	defer res.Iter.Close()
	for n := 0; n < maxCandidates && shared < targetMatches; n++ {
		_, doc, err := res.Iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return nil, err
		}
		all := true
		for i, group := range groups {
			before := scores[i]
			for _, branch := range group {
				match, err := FilterDocumentContext(ctx, doc, branch.filter)
				if err != nil {
					// A sample can include rows the real query never visits.
					// Only propagate cancellation and leave validation to the cursor.
					return make([]int, len(groups)), ctx.Err()
				}
				if match {
					cost := 1
					if scan := branch.plan; scan != nil && scan.bounds != nil {
						cost, err = scan.bounds.TrialKeyCount(ctx, doc, scan.matches.For(doc))
						if err != nil {
							return nil, err
						}
					}
					scores[i] += cost
				}
			}
			all = all && before != scores[i]
		}
		if all {
			shared++
		}
	}
	return scores, nil
}

func (plan *IndexProjection) chooseUnion(ctx context.Context, coll backends.Collection, qp *backends.QueryParams) error {
	groups := append(plan.candidates, plan.branches)
	plan.candidates = nil
	scores, err := trialScores(ctx, coll, qp, groups)
	if err != nil {
		return err
	}
	// Ties between groups use canonical field order independently of
	// the catalog order used to visit branches within a group.
	firstField := func(group []projectionBranch) string {
		first := group[0].field
		for _, branch := range group[1:] {
			first = min(first, branch.field)
		}
		return first
	}
	best := 0
	for i, score := range scores {
		if score < scores[best] || score == scores[best] && firstField(groups[i]) < firstField(groups[best]) {
			best = i
		}
	}
	plan.branches = groups[best]
	return nil
}

func (plan *IndexProjection) choosePrefix(ctx context.Context, coll backends.Collection, qp *backends.QueryParams) (string, error) {
	groups := make([][]projectionBranch, len(plan.competing))
	for i := range groups {
		groups[i] = plan.competing[i : i+1]
	}
	scores, err := trialScores(ctx, coll, qp, groups)
	if err != nil {
		return "", err
	}
	winner := plan.competing[slices.Index(scores, slices.Min(scores))]

	plan.keys = winner.plan.keys
	plan.bounds, plan.reverse, plan.matches = winner.plan.bounds, winner.plan.reverse, winner.plan.matches
	plan.competing = nil
	return winner.name, nil
}

func (branch *projectionBranch) resolve(ctx context.Context, coll backends.Collection, qp *backends.QueryParams) error {
	if len(branch.plan.competing) < 2 {
		return nil
	}
	name, err := branch.plan.choosePrefix(ctx, coll, qp)
	if err == nil {
		branch.name = name
	}
	return err
}

// SingleScan reports whether storage sees the full query before projection.
// Union readers instead count each branch before document deduplication.
func (plan *IndexProjection) SingleScan() bool {
	return plan == nil || (plan.bounds != nil && !plan.spatial && len(plan.branches) == 0)
}

// MeasureUnionKeys attaches a batch counter to the selected scans after
// planning. Trial scans and duplicates removed inside a scan do not count.
func (plan *IndexProjection) MeasureUnionKeys(record func(int, error)) bool {
	if len(plan.branches) == 0 {
		return false
	}
	for _, branch := range plan.branches {
		if branch.plan.bounds == nil || branch.plan.spatial {
			return false
		}
		for _, k := range branch.plan.keys {
			if k.Hashed || k.Text || k.Plane2D || k.Sphere2D {
				return false
			}
		}
	}
	plan.recordKeys = record
	return true
}

// Resolve competing indexes before reporting the union. Branch readers
// still open one at a time and do not overwrite the logical cursor plan.
func (plan *IndexProjection) describeUnion(ctx context.Context, coll backends.Collection, qp *backends.QueryParams) error {
	seen := make(map[string]bool)
	var summaries []string
	var names []string
	for i := range plan.branches {
		branch := &plan.branches[i]
		if err := branch.resolve(ctx, coll, qp); err != nil {
			return err
		}
		if seen[branch.name] {
			continue
		}
		seen[branch.name] = true
		var scan backends.QueryPlanStats
		scan.AddIndex(backends.IndexInfo{Key: branch.plan.keys})
		names = append(names, branch.name)
		summaries = append(summaries, scan.Summary)
	}
	qp.PlanStats.IndexesUsed = names
	qp.PlanStats.Summary = strings.Join(summaries, ", ")
	return nil
}

// QueryIndexProjection opens one ordered scan at a time so a branch
// never holds a database connection while waiting for the next one.
func QueryIndexProjection(ctx context.Context, coll backends.Collection, qp *backends.QueryParams, plan *IndexProjection, closer *iterator.MultiCloser) (*backends.QueryResult, error) {
	if plan != nil && plan.spatial {
		params := *qp
		params.IndexHint = nil
		params.OrderByIndex = false
		params.OrderBy = nil
		params.Limit = 0
		res, err := coll.Query(ctx, &params)
		if err != nil {
			return nil, err
		}
		res.Iter = plan.bounds.Wrap(ctx, res.Iter, true)
		res.Ordered = false
		return res, nil
	}
	if plan != nil && len(plan.competing) > 1 {
		name, err := plan.choosePrefix(ctx, coll, qp)
		if err != nil {
			return nil, err
		}
		qp.IndexHint = name
		ctx = WithIndexProjection(ctx, plan)
	}
	if plan == nil || len(plan.branches) == 0 {
		return coll.Query(ctx, qp)
	}
	if len(plan.candidates) > 0 {
		if err := plan.chooseUnion(ctx, coll, qp); err != nil {
			return nil, err
		}
	}
	if qp.PlanStats != nil {
		if err := plan.describeUnion(ctx, coll, qp); err != nil {
			return nil, err
		}
	}
	// Sorting can close its input before the final metadata projection.
	closer.Add(iterator.CloserFunc(plan.seen.close))
	var source types.DocumentsIterator
	var pos int
	closeSource := func() {
		if source != nil {
			source.Close()
			source = nil
		}
	}
	iter := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		for pos < len(plan.branches) {
			branch := &plan.branches[pos]
			if source == nil {
				if err := branch.resolve(ctx, coll, qp); err != nil {
					return struct{}{}, nil, err
				}
				params := *qp
				params.PlanStats = nil
				params.IndexHint = branch.name
				params.OrderByIndex = true
				params.Sort = nil
				params.OrderBy = nil
				result, err := coll.Query(WithIndexProjection(ctx, branch.plan), &params)
				if err != nil {
					return struct{}{}, nil, err
				}
				source = result.Iter
			}
			_, doc, err := source.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				closeSource()
				pos++
				continue
			}
			if err != nil {
				return struct{}{}, nil, err
			}
			// Count before suppressing documents seen through an earlier index.
			if plan.recordKeys != nil {
				n, countErr := branch.plan.bounds.DistinctKeyCount(ctx, doc, branch.plan.matches.For(doc))
				plan.recordKeys(n, countErr)
				if countErr != nil {
					plan.recordKeys = nil
				}
			}
			id, err := projectionIdentity(doc)
			if err != nil {
				return struct{}{}, nil, err
			}
			if _, seen, err := plan.seen.get(ctx, id); err != nil {
				return struct{}{}, nil, err
			} else if seen {
				continue
			}
			match, err := FilterDocumentContext(ctx, doc, branch.filter)
			if err != nil {
				return struct{}{}, nil, err
			}
			if !match {
				continue
			}
			if err := plan.seen.add(ctx, id, pos); err != nil {
				return struct{}{}, nil, err
			}
			return struct{}{}, doc, nil
		}
		return struct{}{}, nil, iterator.ErrIteratorDone
	})
	return &backends.QueryResult{Iter: iterator.WithClose(iter, func() { iter.Close(); closeSource() })}, nil
}

// WithIndexProjection attaches the key lookup to the cursor lifetime.
func WithIndexProjection(ctx context.Context, lookup *IndexProjection) context.Context {
	if lookup.matches != nil {
		ctx = indexbounds.WithKeyPredicate(ctx, lookup.matches)
	}
	return context.WithValue(ctx, indexProjectionKey{}, lookup)
}

func projectedIndexKey(ctx context.Context, doc *types.Document) (*types.Document, error) {
	lookup, _ := ctx.Value(indexProjectionKey{}).(*IndexProjection)
	if lookup == nil {
		return nil, nil
	}
	if len(lookup.branches) > 0 {
		id, err := projectionIdentity(doc)
		if err != nil {
			return nil, err
		}
		pos, ok, err := lookup.seen.get(ctx, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, nil
		}
		lookup = lookup.branches[pos].plan
	}
	return lookup.bounds.ProjectionKey(doc, lookup.reverse, lookup.matches.For(doc))
}

// ReturnKeyIterator replaces each matching document with its scan key.
// MongoDB retains only sort-key metadata from the user projection.
func ReturnKeyIterator(ctx context.Context, source types.DocumentsIterator, projection *types.Document) (types.DocumentsIterator, error) {
	validated, _, err := ValidateProjection(projection)
	if err != nil {
		return nil, err
	}
	var paths []types.Path
	for _, field := range validated.Keys() {
		expr, ok := must.NotFail(validated.Get(field)).(*types.Document)
		if ok && expr.Has(projectionMeta) && must.NotFail(expr.Get(projectionMeta)) == metaSortKey {
			paths = append(paths, must.NotFail(types.NewPathFromString(field)))
		}
	}
	return iterator.ForFunc(func() (struct{}, *types.Document, error) {
		_, doc, err := source.Next()
		if err != nil {
			return struct{}{}, nil, err
		}
		key, err := projectedIndexKey(ctx, doc)
		if err != nil {
			return struct{}{}, nil, err
		}
		if key == nil {
			key = types.MakeDocument(0)
		}
		for _, path := range paths {
			v, err := metaValue(ctx, metaSortKey, doc, nil)
			if err != nil {
				return struct{}{}, nil, err
			}
			if err := key.SetByPath(path, v); err != nil {
				return struct{}{}, nil, err
			}
		}
		return struct{}{}, key, nil
	}), nil
}

// profilePoints combines scalar alternatives on one path into a single
// membership test. Never split a compound branch into independent lists:
// doing so would lose the correlation between its fields.
func profilePoints(group []*types.Document) *types.Document {
	field := group[0].Command()
	if strings.HasPrefix(field, "$") {
		return nil
	}
	values := types.MakeArray(len(group))
	for _, branch := range group {
		if branch.Len() != 1 || branch.Command() != field {
			return nil
		}
		value, _ := branch.Get(field)
		if expr, ok := value.(*types.Document); ok {
			if expr.Len() != 1 {
				return nil
			}
			value, _ = expr.Get(expr.Command())
			switch expr.Command() {
			case "$eq":
			case "$in":
				items, ok := value.(*types.Array)
				if !ok {
					return nil
				}
				for i := range items.Len() {
					item := must.NotFail(items.Get(i))
					if !scalarIndexOperand(item) {
						return nil
					}
					values.Append(item)
				}
				continue
			default:
				return nil
			}
		}
		if !scalarIndexOperand(value) {
			return nil
		}
		values.Append(value)
	}
	return must.NotFail(types.NewDocument(field, must.NotFail(types.NewDocument("$in", values))))
}

// Bound the number of intermediate combinations per expansion pass.
// A negative remaining budget signals that direct key tests are needed.
const profileExpansionLimit = 1024

// profileAlternatives distributes conjunctions only in the profiler copy.
// Charge products of independent unions against a shared budget before
// allocating them. A flat union needs no expansion.
func profileAlternatives(filter *types.Document, budget *int) []*types.Document {
	filter = backends.ProfileKeyFilter(filter)
	if filter.Len() == 0 || !filter.Has("$and") && !filter.Has("$or") {
		return []*types.Document{filter}
	}
	if _, dup := filter.DuplicateKey(); dup {
		return nil
	}
	local := types.MakeDocument(filter.Len())
	var groups [][]*types.Document
	for _, field := range filter.Keys() {
		value, _ := filter.Get(field)
		if field != "$and" && field != "$or" {
			local.Set(field, value)
			continue
		}
		clauses, ok := value.(*types.Array)
		if !ok || clauses.Len() == 0 {
			return nil
		}
		var union []*types.Document
		for i := range clauses.Len() {
			child, ok := must.NotFail(clauses.Get(i)).(*types.Document)
			if !ok {
				return nil
			}
			parts := profileAlternatives(child, budget)
			if len(parts) == 0 {
				return nil
			}
			if field == "$and" {
				groups = append(groups, parts)
				continue
			}
			for _, part := range parts {
				if part.Len() == 0 {
					return nil
				}
			}
			union = append(union, parts...)
		}
		if field == "$or" {
			groups = append(groups, union)
		}
	}
	// Merge common constraints once, including separate range endpoints.
	var alternatives []*types.Document
	for _, group := range groups {
		if len(groups) > 1 && len(group) > 1 {
			if points := profilePoints(group); points != nil {
				group = []*types.Document{points}
			}
		}
		if len(group) == 1 {
			if !collectProfileBounds(group[0], local) {
				return nil
			}
			continue
		}
		if alternatives == nil {
			alternatives = group
			continue
		}
		if len(group) > *budget/len(alternatives) {
			*budget = -1
			return nil
		}
		*budget -= len(group) * len(alternatives)
		product := make([]*types.Document, 0, len(group)*len(alternatives))
		for _, left := range alternatives {
			for _, right := range group {
				merged := types.MakeDocument(left.Len() + right.Len())
				if !collectProfileBounds(left, merged) || !collectProfileBounds(right, merged) {
					return nil
				}
				product = append(product, merged)
			}
		}
		alternatives = product
	}
	if alternatives == nil {
		return []*types.Document{local}
	}
	if local.Len() > 0 {
		for i, branch := range alternatives {
			clauses := types.MakeArray(2)
			clauses.Append(local, branch)
			alternatives[i] = must.NotFail(types.NewDocument("$and", clauses))
		}
	}
	return alternatives
}

// profileFactors flattens conjunctions while keeping each union intact.
// Merge separate endpoints before compiling direct field constraints.
func profileFactors(filter, common *types.Document, groups *[]*types.Array) bool {
	if _, dup := filter.DuplicateKey(); dup {
		return false
	}
	filter = backends.ProfileKeyFilter(filter)
	for _, field := range filter.Keys() {
		value, _ := filter.Get(field)
		switch field {
		case "$and", "$or":
			parts, ok := value.(*types.Array)
			if !ok || parts.Len() == 0 {
				return false
			}
			if field == "$or" {
				*groups = append(*groups, parts)
				continue
			}
			for i := range parts.Len() {
				child, ok := must.NotFail(parts.Get(i)).(*types.Document)
				if !ok || !profileFactors(child, common, groups) {
					return false
				}
			}
		default:
			if !collectProfileBounds(must.NotFail(types.NewDocument(field, value)), common) {
				return false
			}
		}
	}
	return true
}

// profileFactor represents either a leaf, a union, or a conjunction.
// A leaf selects its constrained positions. A group tracks all positions
// used by any child to detect shared paths in conjunctions.
// Positions are relative to the full index even inside a nested union.
type profileFactor struct {
	positions []int
	children  []*profileFactor
	union     bool
	leaf      *profileKeyBranch
	slot      int
}

func compileProfileFactor(filter *types.Document, index *backends.IndexInfo, leaves *[]*profileKeyBranch, shared map[string]bool) *profileFactor {
	common := types.MakeDocument(0)
	var groups []*types.Array
	if !profileFactors(filter, common, &groups) {
		return nil
	}
	var children []*profileFactor
	if common.Len() > 0 {
		fields, _ := profileBoundFields(common)
		if fields == nil {
			return nil
		}
		sub := backends.IndexInfo{}
		f := &profileFactor{slot: len(*leaves)}
		for j, key := range index.Key {
			if fields.Has(key.Field) {
				sub.Key = append(sub.Key, key)
				f.positions = append(f.positions, j)
			}
		}
		if len(f.positions) != fields.Len() {
			return nil
		}
		f.leaf = compileProfileBranch(&FindParams{Filter: common}, &sub, nil)
		if f.leaf == nil || f.leaf.plan.matches == nil {
			return nil
		}
		*leaves = append(*leaves, f.leaf)
		children = append(children, f)
	}
	for _, group := range groups {
		u := &profileFactor{union: true}
		used := make([]bool, len(index.Key))
		for i := range group.Len() {
			child, ok := must.NotFail(group.Get(i)).(*types.Document)
			if !ok {
				return nil
			}
			part := compileProfileFactor(child, index, leaves, shared)
			if part == nil {
				return nil
			}
			for _, pos := range part.positions {
				if !used[pos] {
					used[pos] = true
					u.positions = append(u.positions, pos)
				}
			}
			u.children = append(u.children, part)
		}
		children = append(children, u)
	}
	if len(children) == 0 {
		return nil
	}
	if len(children) == 1 {
		return children[0]
	}
	result := &profileFactor{children: children}
	// Only an intersection across different children needs an array
	// check. Repeated paths within a union are alternatives.
	owners := make(map[string]*profileFactor)
	used := make([]bool, len(index.Key))
	for _, part := range children {
		for _, pos := range part.positions {
			root, _, _ := strings.Cut(index.Key[pos].Field, ".")
			if owner := owners[root]; owner != nil && owner != part {
				shared[root] = true
			}
			owners[root] = part
			if !used[pos] {
				used[pos] = true
				result.positions = append(result.positions, pos)
			}
		}
	}
	return result
}

func (f *profileFactor) matches(values, tmp []any, active []func([]any) bool) bool {
	if f.leaf != nil {
		if active[f.slot] == nil {
			return false
		}
		for j, pos := range f.positions {
			tmp[j] = values[pos]
		}
		return active[f.slot](tmp[:len(f.positions)])
	}
	for _, child := range f.children {
		if child.matches(values, tmp, active) == f.union {
			return f.union
		}
	}
	return !f.union
}

// Evaluate the logical tree directly when distributing unions would
// exceed the expansion budget or a branch skips index fields. Skipped
// positions still participate in full-key expansion and deduplication.
func factoredKeyCounter(p *FindParams, index *backends.IndexInfo, decoded []string) func(context.Context, *types.Document) (int, error) {
	if p.Min.Len() != 0 || p.Max.Len() != 0 {
		return nil
	}
	params := *p
	params.Filter = types.MakeDocument(0)
	base := compileProfileBranch(&params, index, decoded)
	if base == nil {
		return nil
	}
	var leaves []*profileKeyBranch
	shared := make(map[string]bool)
	root := compileProfileFactor(p.Filter, index, &leaves, shared)
	if root == nil {
		return nil
	}
	var checks []profileRange
	for _, pos := range root.positions {
		path := index.Key[pos].Field
		name, _, _ := strings.Cut(path, ".")
		if shared[name] {
			checks = append(checks, profileRange{path: strings.Split(path, ".")})
		}
	}
	return func(ctx context.Context, doc *types.Document) (int, error) {
		if predicate := index.PartialFilterExpression; predicate != nil {
			member, err := FilterDocumentContext(ctx, doc, predicate)
			if err != nil || !member {
				return 0, err
			}
		}
		// Different elements may satisfy separate conditions. The
		// profiler cannot infer a single key intersection in that case.
		for _, check := range checks {
			if check.hasArray(doc) {
				return 0, errors.New("cannot intersect multikey profile bounds")
			}
		}
		active := make([]func([]any) bool, len(leaves))
		for i, leaf := range leaves {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			ok, err := leaf.accepts(ctx, doc)
			if err != nil {
				return 0, err
			}
			if ok {
				active[i] = leaf.plan.matches.For(doc)
			}
		}
		tmp := make([]any, len(index.Key))
		return base.plan.bounds.DistinctKeyCount(ctx, doc, func(values []any) bool {
			return root.matches(values, tmp, active)
		})
	}
}

// CollatedKeyCounter counts encoded tuples with the same interval and union
// rules as ordinary indexes. Membership predicates see the original BSON.
func CollatedKeyCounter(p *FindParams, index *backends.IndexInfo, decoded []string, encode aggregations.Collation) func(context.Context, *types.Document) (int, error) {
	scan := *p
	plain := *index
	plain.Collation = nil
	partial := plain.PartialFilterExpression
	if partial != nil && len(decoded) > 0 && !partialFieldsDecoded(partial, decoded) {
		return nil
	}
	plain.PartialFilterExpression = nil
	// Only scalar comparisons and logical combinations are accepted by the
	// binary counter. Transform their values, never the field or operator names.
	transform := func(doc *types.Document) *types.Document {
		if doc == nil {
			return nil
		}
		return encode.Key(doc).(*types.Document)
	}
	scan.Filter, scan.Min, scan.Max = transform(scan.Filter), transform(scan.Min), transform(scan.Max)
	count := FindKeyCounter(&scan, &plain, decoded)
	if count == nil {
		return nil
	}
	roots := make(map[string]struct{})
	for _, k := range index.Key {
		if k.Hashed || k.Plane2D || k.Sphere2D || k.Text {
			return nil
		}
		root, _, _ := strings.Cut(k.Field, ".")
		roots[root] = struct{}{}
	}
	return func(ctx context.Context, doc *types.Document) (int, error) {
		if partial != nil {
			member, err := FilterDocumentContext(aggregations.WithCollation(ctx, encode), doc, partial)
			if err != nil || !member {
				return 0, err
			}
		}
		keys := types.MakeDocument(len(roots))
		for root := range roots {
			if v, err := doc.Get(root); err == nil {
				keys.Set(root, encode.Key(v))
			}
		}
		return count(aggregations.WithCollation(ctx, nil), keys)
	}
}

// ProfileUnionFilters assigns each alternative to a unique index prefix.
// Group overlapping intervals before counting so an index entry contributes
// once even if multiple alternatives match it.
func ProfileUnionFilters(filter *types.Document, indexes []backends.IndexInfo) []*types.Document {
	budget := profileExpansionLimit
	alternatives := profileAlternatives(filter, &budget)
	if len(indexes) < 2 || len(alternatives) < len(indexes) || budget < 0 || len(alternatives) > profileExpansionLimit {
		return nil
	}
	choices := make([][]int, len(alternatives))
	for pos, branch := range alternatives {
		normalized := types.MakeDocument(branch.Len())
		if !collectProfileBounds(branch, normalized) || normalized.Len() == 0 {
			return nil
		}
		alternatives[pos] = normalized
		fields, _ := profileBoundFields(normalized)
		if fields == nil {
			return nil
		}
		for i, index := range indexes {
			if fields.Len() > len(index.Key) {
				continue
			}
			matches := true
			for _, k := range index.Key[:fields.Len()] {
				if !fields.Has(k.Field) {
					matches = false
					break
				}
			}
			if !matches {
				continue
			}
			// An automatic hash lookup needs the hashed component as well
			// as all leading fields. A shorter ordinary prefix cannot probe it.
			if slices.ContainsFunc(index.Key, func(k backends.IndexKeyPair) bool { return k.Hashed }) {
				params := backends.QueryParams{Filter: normalized}
				if _, ok := params.HashedLookupPrefix(index); !ok {
					continue
				}
			}
			choices[pos] = append(choices[pos], i)
		}
	}
	assignment := assignUnionBranches(choices, len(indexes))
	if assignment == nil {
		return nil
	}
	groups := make([]*types.Array, len(indexes))
	for pos, selected := range assignment {
		if groups[selected] == nil {
			groups[selected] = types.MakeArray(1)
		}
		groups[selected].Append(alternatives[pos])
	}
	filters := make([]*types.Document, len(groups))
	for i, group := range groups {
		filters[i] = must.NotFail(types.NewDocument("$or", group))
	}
	return filters
}

// assignUnionBranches requires each reported index to serve at least one
// alternative. An uncovered index with only one remaining candidate forces
// that assignment. Removing that branch can force another index in turn.
// If choices remain, guessing could count the wrong multikey tuples.
func assignUnionBranches(choices [][]int, indexes int) []int {
	assigned := make([]int, len(choices))
	covered := make([]bool, indexes)
	// Track the number and sum of unassigned branch positions per index
	// so the last position is available without rescanning the branches.
	type remaining struct{ count, sum int }
	candidates := make([]remaining, indexes)
	for pos, options := range choices {
		switch len(options) {
		case 0:
			return nil
		case 1:
			assigned[pos] = options[0]
			covered[options[0]] = true
		default:
			assigned[pos] = -1
			for _, i := range options {
				candidates[i].count++
				candidates[i].sum += pos
			}
		}
	}
	var queue []int
	for i, c := range candidates {
		if !covered[i] && c.count == 1 {
			queue = append(queue, i)
		}
	}
	for len(queue) > 0 {
		i := queue[0]
		queue = queue[1:]
		if candidates[i].count == 0 {
			return nil
		}
		pos := candidates[i].sum
		assigned[pos] = i
		covered[i] = true
		for _, other := range choices[pos] {
			if covered[other] {
				continue
			}
			c := &candidates[other]
			c.count--
			c.sum -= pos
			if c.count == 1 {
				queue = append(queue, other)
			}
		}
	}
	if slices.Contains(covered, false) || slices.Contains(assigned, -1) {
		return nil
	}
	return assigned
}

// HashUnionKeyCounter counts the stored hash bucket before the final BSON
// equality check. Hash indexes reject arrays, so overlapping alternatives
// contribute at most one entry per document to this index.
func HashUnionKeyCounter(filter *types.Document, index *backends.IndexInfo, decoded []string) func(context.Context, *types.Document) (int, error) {
	var field string
	for _, key := range index.Key {
		root, _, _ := strings.Cut(key.Field, ".")
		if len(decoded) > 0 && !slices.Contains(decoded, root) {
			return nil
		}
		if key.Hashed {
			field = key.Field
			break
		}
	}
	if field == "" {
		return nil
	}
	path := strings.Split(field, ".")
	var prefixOnly []*types.Document
	buckets := make(map[int64][]*types.Document)
	budget := profileExpansionLimit
	alternatives := profileAlternatives(filter, &budget)
	if len(alternatives) == 0 || budget < 0 {
		return nil
	}
	for _, branch := range alternatives {
		params := backends.QueryParams{Filter: branch}
		prefix, ok := params.HashedLookupPrefix(*index)
		if !ok {
			// A single compound index may also serve an ordinary
			// equality or membership scan on its leading fields.
			leading := types.MakeDocument(branch.Len())
			if !collectProfileBounds(branch, leading) || leading.Len() == 0 || leading.Len() >= len(index.Key) {
				return nil
			}
			for _, key := range index.Key[:leading.Len()] {
				operand, _ := leading.Get(key.Field)
				if spec, ok := operand.(*types.Document); ok && (spec.Len() != 1 || !spec.Has("$eq") && !spec.Has("$in")) {
					return nil
				}
				if key.Hashed || len(backends.HashedEqualityValues(leading, key.Field)) == 0 {
					return nil
				}
			}
			prefixOnly = append(prefixOnly, leading)
			continue
		}
		hashes := backends.ScalarEqualityHashes(backends.HashedEqualityValues(branch, field))
		if len(hashes) == 0 {
			return nil
		}
		for _, raw := range hashes {
			hash := raw.(int64)
			// Repeated operands and numeric variants can probe one bucket.
			prefixes := buckets[hash]
			if len(prefixes) == 0 || prefixes[len(prefixes)-1] != prefix {
				buckets[hash] = append(prefixes, prefix)
			}
		}
	}
	return func(ctx context.Context, doc *types.Document) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		for _, prefix := range prefixOnly {
			match, err := FilterDocumentContext(ctx, doc, prefix)
			if err != nil {
				return 0, err
			}
			if match {
				return 1, nil
			}
		}
		value, err := backends.HashedIndexPathValue(doc, path)
		if err != nil {
			return 0, err
		}
		hash, err := bson.HashedIndexKey(value)
		if err != nil {
			return 0, err
		}
		for _, prefix := range buckets[hash] {
			if prefix == nil {
				return 1, nil
			}
			match, err := FilterDocumentContext(ctx, doc, prefix)
			if err != nil {
				return 0, err
			}
			if match {
				return 1, nil
			}
		}
		return 0, nil
	}
}

// FindKeyCounter measures ordinary index entries before the result filter,
// projection and skip. Reject plans with predicates that could discard keys
// inside storage before they reach the profiler.
func FindKeyCounter(p *FindParams, index *backends.IndexInfo, decoded []string) func(context.Context, *types.Document) (int, error) {
	if index == nil || index.Collation != nil || p.Collation != nil {
		return nil
	}
	budget := profileExpansionLimit
	filters := profileAlternatives(p.Filter, &budget)
	// Even a small product can have alternatives that cannot merge
	// into one BSON predicate, such as intersecting point lists.
	if budget < 0 || len(filters) == 0 {
		return factoredKeyCounter(p, index, decoded)
	}
	branches := make([]*profileKeyBranch, len(filters))
	for i, filter := range filters {
		branchParams := *p
		branchParams.Filter = filter
		branches[i] = compileProfileBranch(&branchParams, index, decoded)
		if branches[i] == nil {
			// A prefix predicate stops at the first missing field. Use
			// the same positional checks as large unions for gaps.
			if filter.Len() <= len(index.Key) {
				for _, key := range index.Key[:filter.Len()] {
					if !filter.Has(key.Field) {
						return factoredKeyCounter(p, index, decoded)
					}
				}
			}
			return nil
		}
	}
	return func(ctx context.Context, doc *types.Document) (int, error) {
		// Membership plans can return a superset during concurrent index DDL.
		if predicate := index.PartialFilterExpression; predicate != nil {
			member, err := FilterDocumentContext(ctx, doc, predicate)
			if err != nil || !member {
				return 0, err
			}
		}

		// Apply the union before deduplicating array keys. Adding the per-branch
		// totals would count an entry in overlapping intervals more than once.
		if len(branches) == 1 {
			ok, err := branches[0].accepts(ctx, doc)
			if err != nil || !ok {
				return 0, err
			}
			return branches[0].plan.bounds.DistinctKeyCount(ctx, doc, branches[0].plan.matches.For(doc))
		}
		active, err := activeProfileBranches(ctx, doc, branches)
		if err != nil || len(active) == 0 {
			return 0, err
		}
		predicates := make([]func([]any) bool, len(active))
		for i, branch := range active {
			predicates[i] = branch.plan.matches.For(doc)
		}
		return branches[0].plan.bounds.DistinctKeyCount(ctx, doc, func(values []any) bool {
			for _, matches := range predicates {
				if matches == nil || matches(values) {
					return true
				}
			}
			return false
		})
	}
}

type profileKeyBranch struct {
	plan         *IndexProjection
	scalarRanges []profileRange
}

func activeProfileBranches(ctx context.Context, doc *types.Document, branches []*profileKeyBranch) ([]*profileKeyBranch, error) {
	active := make([]*profileKeyBranch, 0, len(branches))
	for _, branch := range branches {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ok, err := branch.accepts(ctx, doc)
		if err != nil {
			return nil, err
		}
		if ok {
			active = append(active, branch)
		}
	}
	return active, nil
}

func (b *profileKeyBranch) accepts(ctx context.Context, doc *types.Document) (bool, error) {
	// The planner uses only the upper bound for an uncorrelated
	// multikey range. A scalar path must satisfy both endpoints.
	for _, r := range b.scalarRanges {
		if r.hasArray(doc) {
			continue
		}
		matches, err := FilterDocumentContext(ctx, doc, r.filter)
		if err != nil || !matches {
			return false, err
		}
	}

	return true, nil
}

// profileBoundFields exposes indexed leaves for prefix validation while
// preserving the identity of each enclosing object $elemMatch.
func profileBoundFields(filter *types.Document) (*types.Document, map[string]*types.Document) {
	fields := filter
	var scopes map[string]*types.Document
	var expand func(string, *types.Document, *types.Document) bool
	expand = func(parent string, child, outer *types.Document) bool {
		if _, dup := child.DuplicateKey(); dup {
			return false
		}
		for _, name := range child.Keys() {
			path := parent + "." + name
			if name == "" || strings.HasPrefix(name, "$") || strings.Contains(name, "..") || strings.HasSuffix(name, ".") || strings.HasPrefix(name, ".") || fields.Has(path) {
				return false
			}
			operand, _ := child.Get(name)
			if nested := profileElement(operand); nested != nil {
				if !expand(path, nested, outer) {
					return false
				}
				continue
			}
			if d, ok := operand.(*types.Document); ok && d.Has("$elemMatch") {
				return false
			}
			fields.Set(path, operand)
			scopes[path] = outer
		}
		return true
	}
	for _, field := range filter.Keys() {
		raw, _ := filter.Get(field)
		child := profileElement(raw)
		if child == nil {
			continue
		}
		if scopes == nil {
			scopes = make(map[string]*types.Document)
			fields = filter.DeepCopy()
		}
		fields.Remove(field)
		if !expand(field, child, child) {
			return nil, nil
		}
	}
	return fields, scopes
}

func profileElement(raw any) *types.Document {
	expr, ok := raw.(*types.Document)
	if !ok || expr.Len() != 1 || !expr.Has("$elemMatch") {
		return nil
	}
	value, _ := expr.Get("$elemMatch")
	child, ok := value.(*types.Document)
	if !ok || child.Len() == 0 || strings.HasPrefix(child.Command(), "$") {
		return nil
	}
	return child
}

func compileProfileBranch(p *FindParams, index *backends.IndexInfo, decoded []string) *profileKeyBranch {
	if _, duplicate := p.Filter.DuplicateKey(); duplicate {
		return nil
	}
	if p.Filter.Len() > 0 && p.Filter.Has("$and") {
		normalized := types.MakeDocument(p.Filter.Len())
		if !collectProfileBounds(p.Filter, normalized) {
			return nil
		}
		copyParams := *p
		copyParams.Filter = normalized
		p = &copyParams
	}
	if predicate := index.PartialFilterExpression; predicate != nil {
		if len(decoded) > 0 && !partialFieldsDecoded(predicate, decoded) {
			return nil
		}
		// A non-key condition guaranteed by membership cannot discard any
		// entries. Keep indexed conditions because they restrict individual
		// array keys even when the document satisfies the partial predicate.
		if p.Filter.Len() > 0 {
			keyFilter := types.MakeDocument(p.Filter.Len())
			for _, field := range p.Filter.Keys() {
				value, _ := p.Filter.Get(field)
				if slices.ContainsFunc(index.Key, func(k backends.IndexKeyPair) bool { return k.Field == field }) {
					keyFilter.Set(field, value)
					continue
				}
				implied, err := FilterImplies(predicate, must.NotFail(types.NewDocument(field, value)))
				if err != nil || !implied {
					return nil
				}
			}
			copyParams := *p
			copyParams.Filter = keyFilter
			p = &copyParams
		}
	}
	fields, scopes := profileBoundFields(p.Filter)
	if fields == nil && p.Filter != nil || fields.Len() > len(index.Key) {
		return nil
	}
	var scalarRanges []profileRange
	roots := map[string]*types.Document{}
	for i, k := range index.Key {
		// Explicit bounds describe stored hash values. Equality lookups
		// instead rely on the backend's confirmed bucket and prefix.
		if k.Hashed && (p.Min.Len() == 0 && p.Max.Len() == 0 || p.Filter.Len() != 0 ||
			index.Sparse || index.PartialFilterExpression != nil) {
			return nil
		}
		if k.Text || k.Plane2D || k.Sphere2D {
			return nil
		}
		root, _, _ := strings.Cut(k.Field, ".")
		// An unprojected trailing field can still expand a compound key.
		if len(decoded) > 0 && !slices.Contains(decoded, root) {
			return nil
		}
		if i >= fields.Len() {
			continue
		}
		scope := scopes[k.Field]
		if prior, seen := roots[root]; seen && (scope == nil || prior != scope) {
			return nil
		}
		roots[root] = scope
		v, err := fields.Get(k.Field)
		if err != nil || p.Min.Len() != 0 || p.Max.Len() != 0 {
			return nil
		}
		if expr, ok := v.(*types.Document); ok {
			scoped := expr.Len() == 1 && expr.Has("$elemMatch")
			if scoped {
				elem, _ := expr.Get("$elemMatch")
				expr, ok = elem.(*types.Document)
				if !ok {
					return nil
				}
			}
			if profileRangeExpression(expr) {
				if !scoped && scope == nil && expr.Len() == 2 {
					scalarRanges = append(scalarRanges, profileRange{path: strings.Split(k.Field, "."), filter: must.NotFail(types.NewDocument(k.Field, expr))})
				}
				continue
			}
			if expr.Len() != 1 {
				return nil
			}
			op := expr.Command()
			v, _ = expr.Get(op)
			switch op {
			case "$eq":
			case "$in":
				a, ok := v.(*types.Array)
				if !ok {
					return nil
				}
				for j := range a.Len() {
					item, _ := a.Get(j)
					if !scalarIndexOperand(item) {
						return nil
					}
				}
				continue
			default:
				return nil
			}
		}
		if !scalarIndexOperand(v) {
			return nil
		}
	}
	plan, err := projectionScan(index, p, false, nil)
	if err != nil {
		return nil
	}
	if index.Sparse {
		plan.bounds.SetSparse()
	}

	return &profileKeyBranch{plan: plan, scalarRanges: scalarRanges}
}

// Normalize only the profiler's copy. Merge separate endpoints but never
// combine two $elemMatch clauses, which may refer to different elements.
func collectProfileBounds(filter, out *types.Document) bool {
	if _, duplicate := filter.DuplicateKey(); duplicate {
		return false
	}
	for _, field := range filter.Keys() {
		value, _ := filter.Get(field)
		if field == "$and" {
			branches, ok := value.(*types.Array)
			if !ok || branches.Len() == 0 {
				return false
			}
			for i := range branches.Len() {
				raw, _ := branches.Get(i)
				branch, ok := raw.(*types.Document)
				if !ok || !collectProfileBounds(backends.ProfileKeyFilter(branch), out) {
					return false
				}
			}
			continue
		}
		if previous, err := out.Get(field); err == nil {
			a, aok := previous.(*types.Document)
			b, bok := value.(*types.Document)
			if !aok || !bok || a.Len() != 1 || b.Len() != 1 || a.Command() == b.Command() {
				return false
			}
			merged := a.DeepCopy()
			endpoint, _ := b.Get(b.Command())
			merged.Set(b.Command(), endpoint)
			if !profileRangeExpression(merged) {
				return false
			}
			value = merged
		}
		out.Set(field, value)
	}
	return true
}

type profileRange struct {
	path   []string
	filter *types.Document
}

func (r profileRange) hasArray(doc *types.Document) bool {
	for _, part := range r.path {
		value, _ := doc.Get(part)
		switch v := value.(type) {
		case *types.Array:
			return true
		case *types.Document:
			doc = v
		default:
			return false
		}
	}
	return false
}

// Permit one lower and one upper comparison, in either BSON field order.
func profileRangeExpression(expr *types.Document) bool {
	if expr.Len() < 1 || expr.Len() > 2 {
		return false
	}
	var lower, upper bool
	for _, op := range expr.Keys() {
		v, _ := expr.Get(op)
		if !scalarIndexOperand(v) {
			return false
		}
		switch op {
		case "$gt", "$gte":
			if lower {
				return false
			}
			lower = true
		case "$lt", "$lte":
			if upper {
				return false
			}
			upper = true
		default:
			return false
		}
	}
	return true
}

// Partial filters allow field predicates and nested logical branches.
// A missing decoded field is indistinguishable from an absent BSON value.
func partialFieldsDecoded(filter *types.Document, decoded []string) bool {
	for _, field := range filter.Keys() {
		if field == "$and" || field == "$or" {
			raw, _ := filter.Get(field)
			clauses, ok := raw.(*types.Array)
			if !ok {
				return false
			}
			for i := range clauses.Len() {
				value, _ := clauses.Get(i)
				child, ok := value.(*types.Document)
				if !ok || !partialFieldsDecoded(child, decoded) {
					return false
				}
			}
			continue
		}
		root, _, _ := strings.Cut(field, ".")
		if strings.HasPrefix(root, "$") || !slices.Contains(decoded, root) {
			return false
		}
	}
	return true
}

func scalarIndexOperand(v any) bool {
	switch v.(type) {
	case *types.Array, *types.Document, types.Regex:
		return false
	}
	return true
}
