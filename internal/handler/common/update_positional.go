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
	"slices"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// errPositionalNoMatch is MongoDB's answer when the query did not match an
// element of the array that the positional operator names.
const errPositionalNoMatch = "The positional operator did not find the match needed from the query."

// resolvePositional returns update with every "<array>.$" path segment of its
// operator documents replaced by the index of the first element of <array>
// that matches the filter's conditions on that array, as MongoDB's positional
// $ operator does: {"members.userId": x} with {$set: {"members.$.isAdmin": true}}
// sets isAdmin on the member whose userId is x. An update without "$" segments
// is returned as it is.
func resolvePositional(doc, filter, update *types.Document) (*types.Document, error) {
	if !hasPositional(update) {
		return update, nil
	}

	out := must.NotFail(types.NewDocument())

	for _, op := range update.Keys() {
		v := must.NotFail(update.Get(op))

		fields, ok := v.(*types.Document)
		if !ok {
			out.Set(op, v)
			continue
		}

		resolved := must.NotFail(types.NewDocument())

		for _, key := range fields.Keys() {
			value := must.NotFail(fields.Get(key))

			if op == "$rename" {
				if s, ok := value.(string); hasPositionalSegment(key) || (ok && hasPositionalSegment(s)) {
					return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
						"The source and destination fields for $rename may not be dynamic: "+key)
				}
			}

			k, err := resolvePositionalPath(doc, filter, key)
			if err != nil {
				return nil, err
			}

			if resolved.Has(k) {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrConflictingUpdateOperators,
					"conflicting positional updates at '"+k+"'")
			}
			resolved.Set(k, value)
		}

		out.Set(op, resolved)
	}

	return out, nil
}

// hasPositional reports whether any operator document of update has a key
// with a "$" path segment.
func hasPositional(update *types.Document) bool {
	for _, op := range update.Keys() {
		fields, ok := must.NotFail(update.Get(op)).(*types.Document)
		if !ok {
			continue
		}

		for _, key := range fields.Keys() {
			if hasPositionalSegment(key) {
				return true
			}

			if s, ok := must.NotFail(fields.Get(key)).(string); ok && op == "$rename" && hasPositionalSegment(s) {
				return true
			}
		}
	}

	return false
}

func hasPositionalSegment(path string) bool {
	for _, s := range strings.Split(path, ".") {
		if s == "$" {
			return true
		}
	}

	return false
}

// resolvePositionalPath replaces the first "$" segment of path; MongoDB
// allows only one positional operator in a path.
func resolvePositionalPath(doc, filter *types.Document, path string) (string, error) {
	segments := strings.Split(path, ".")

	at := -1

	for i, s := range segments {
		if s != "$" {
			continue
		}

		if at >= 0 {
			return "", handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
				"Too many positional (i.e. '$') elements found in path '"+path+"'")
		}

		at = i
	}

	if at < 0 {
		return path, nil
	}

	if at == 0 {
		return "", handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, errPositionalNoMatch)
	}

	prefix := strings.Join(segments[:at], ".")

	i, err := positionalIndex(doc, filter, prefix)
	if err != nil {
		return "", err
	}

	segments[at] = strconv.Itoa(i)

	return strings.Join(segments, "."), nil
}

type positionalPredicate struct {
	key   string
	value any
	rank  int
}

// MongoDB orders the positive match expressions by type and then by path.
// Each matching conjunct can supply a position, so the last such predicate
// supplies the index. $elemMatch itself remains a single predicate.
var positionalPredicateOrder = []string{
	"$elemMatch", "$size", "$eq", "$lte", "$lt", "$gt", "$gte", "$regex", "$mod",
	"$exists", "$in", "$bitsAllSet", "$bitsAllClear", "$bitsAnySet", "$bitsAnyClear", "$type",
}

func positionalPredicates(filter *types.Document, prefix string) []positionalPredicate {
	var candidates []positionalPredicate
	values := filter.Values()
	for i, key := range filter.Keys() {
		value := values[i]
		switch key {
		case "$and", "$or":
			clauses, ok := value.(*types.Array)
			if !ok {
				continue
			}
			if key == "$and" || clauses.Len() == 1 {
				for i := 0; i < clauses.Len(); i++ {
					if child, ok := must.NotFail(clauses.Get(i)).(*types.Document); ok {
						candidates = append(candidates, positionalPredicates(child, prefix)...)
					}
				}
			} else if field, values, ok := positionalOrEqualities(clauses); ok {
				synthetic := must.NotFail(types.NewDocument(field, must.NotFail(types.NewDocument("$in", values))))
				candidates = append(candidates, positionalPredicates(synthetic, prefix)...)
			}
			continue
		}

		if prefix != "" && key != prefix {
			suffix, ok := strings.CutPrefix(key, prefix+".")
			index, _, _ := strings.Cut(suffix, ".")
			if !ok || parsePositionalIndex(index) {
				continue
			}
		}
		switch expr := value.(type) {
		case *types.Document:
			if operators.IsOperator(expr) {
				for _, op := range expr.Keys() {
					rank := slices.Index(positionalPredicateOrder, op)
					if rank < 0 || op == "$exists" && must.NotFail(expr.Get(op)) == false {
						continue
					}
					single := must.NotFail(types.NewDocument(op, must.NotFail(expr.Get(op))))
					if op == "$regex" && expr.Has("$options") {
						single.Set("$options", must.NotFail(expr.Get("$options")))
					}
					candidates = append(candidates, positionalPredicate{key: key, value: single, rank: rank})
				}
				continue
			}
		case types.Regex:
			candidates = append(candidates, positionalPredicate{key: key, value: value, rank: slices.Index(positionalPredicateOrder, "$regex")})
			continue
		}
		candidates = append(candidates, positionalPredicate{key: key, value: value, rank: slices.Index(positionalPredicateOrder, "$eq")})
	}
	return candidates
}

func parsePositionalIndex(segment string) bool {
	if segment == "" || len(segment) > 1 && segment[0] == '0' {
		return false
	}
	for i := range len(segment) {
		if segment[i] < '0' || segment[i] > '9' {
			return false
		}
	}
	return true
}

// An OR of equalities on the same path can supply a position through the
// equivalent IN predicate. Other disjunctions do not supply a match key.
func positionalOrEqualities(clauses *types.Array) (string, *types.Array, bool) {
	values := types.MakeArray(clauses.Len())
	var field string
	for i := 0; i < clauses.Len(); i++ {
		doc, ok := must.NotFail(clauses.Get(i)).(*types.Document)
		if !ok || doc.Len() != 1 {
			return "", nil, false
		}
		key := doc.Keys()[0]
		if strings.HasPrefix(key, "$") || i > 0 && key != field {
			return "", nil, false
		}
		value := must.NotFail(doc.Get(key))
		if expr, ok := value.(*types.Document); ok && operators.IsOperator(expr) {
			var err error
			if expr.Len() != 1 {
				return "", nil, false
			}
			value, err = expr.Get("$eq")
			if err != nil {
				return "", nil, false
			}
		} else if _, regex := value.(types.Regex); regex {
			return "", nil, false
		}
		field = key
		values.Append(value)
	}
	return field, values, values.Len() != 0
}

func positionalIndex(doc, filter *types.Document, prefix string) (int, error) {
	index, err := matchingPositionalIndex(doc, filter, prefix)
	if err != nil {
		return 0, err
	}
	if index < 0 {
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, errPositionalNoMatch)
	}
	return index, nil
}

// matchingPositionalIndex locates the array index supplied by the query. A
// prefix limits updates to their own array. Find projections can use an index
// from a different array named by the query.
func matchingPositionalIndex(doc, filter *types.Document, prefix string) (int, error) {
	candidates := positionalPredicates(filter, prefix)
	slices.SortStableFunc(candidates, func(a, b positionalPredicate) int {
		if n := cmp.Compare(a.rank, b.rank); n != 0 {
			return n
		}
		return strings.Compare(a.key, b.key)
	})
	for j := len(candidates) - 1; j >= 0; j-- {
		candidate := candidates[j]
		arrayPath := prefix
		if arrayPath == "" {
			arrayPath = positionalArrayPath(doc, candidate.key)
			if arrayPath == "" {
				continue
			}
		}
		path, err := types.NewPathFromString(arrayPath)
		if err != nil {
			return -1, err
		}
		value, _ := doc.GetByPath(path)
		arr, ok := value.(*types.Array)
		if !ok {
			continue
		}
		probe := types.MakeDocument(1)
		for i := 0; i < arr.Len(); i++ {
			if err := probe.SetByPath(path, must.NotFail(types.NewArray(must.NotFail(arr.Get(i))))); err != nil {
				return -1, lazyerrors.Error(err)
			}
			matched, err := filterDocumentPair(probe, candidate.key, candidate.value)
			if err != nil {
				return -1, lazyerrors.Error(err)
			}
			if matched {
				return i, nil
			}
		}
	}
	return -1, nil
}

func positionalArrayPath(doc *types.Document, key string) string {
	path, err := types.NewPathFromString(key)
	if err != nil {
		return ""
	}
	var prefix types.Path
	parts := path.Slice()
	for i, part := range parts {
		prefix = prefix.Append(part)
		value, err := doc.GetByPath(prefix)
		if err != nil {
			return ""
		}
		if _, ok := value.(*types.Array); ok {
			if i+1 < len(parts) && parsePositionalIndex(parts[i+1]) {
				// Explicit array indexes do not supply a positional match key.
				return ""
			}
			return prefix.String()
		}
	}
	return ""
}
