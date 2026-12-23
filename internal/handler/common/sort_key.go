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
	"fmt"
	"slices"
	"strconv"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// DocumentSort generates correlated BSON sort keys and compares them.
type DocumentSort struct {
	transform aggregations.Collation
	fields    []sortField
	textScore func(*types.Document) (float64, error)
}

type sortField struct {
	path     []string
	metadata string
	order    types.SortType
}

type sortBranch struct {
	value any
	path  []string
	done  bool
}

// WithCollation binds a comparison transform to a private copy of a compiled sort.
func (s DocumentSort) WithCollation(locale aggregations.Collation) *DocumentSort {
	s.transform = locale
	return &s
}

// Key chooses the first compound key in the requested ordering. Fields that
// encounter the same array expand together, with one candidate per element.
func (s *DocumentSort) Key(doc *types.Document) ([]any, error) {
	branches := make([]sortBranch, len(s.fields))
	for i, field := range s.fields {
		if field.metadata != "" {
			var value float64
			var available bool
			switch field.metadata {
			case metaTextScore:
				value, available = doc.TextScore()
				if !available && s.textScore != nil {
					var err error
					value, err = s.textScore(doc)
					if err != nil {
						return nil, err
					}
					available = true
				}
			case "searchScore":
				var meta *types.Document
				value, meta = doc.SearchMetadata()
				available = meta != nil
			case "score":
				value, available = doc.Score()
			default:
				value, available = doc.VectorSearchScore()
			}
			if !available {
				return nil, unavailableSortMetadata(field.metadata)
			}
			branches[i] = sortBranch{value: value, done: true}
			continue
		}
		branches[i] = sortBranch{value: doc, path: field.path}
	}
	key := make([]any, len(s.fields))
	_, err := s.expand(branches, key, false)
	return key, err
}

func unavailableSortMetadata(keyword string) error {
	return handlererrors.NewCommandErrorMsg(40218, "query requires "+keyword+" metadata, but it is not available")
}

// Compare orders two keys produced by the same sort specification.
func (s *DocumentSort) Compare(a, b []any) int {
	for i, field := range s.fields {
		if order := types.CompareSortKeys(a[i], b[i], field.order); order != types.Equal {
			return int(order)
		}
	}
	return 0
}

// expand resolves each branch to its next array or leaf. At most one array
// can be expanded at each level, even when several paths use that array.
func (s *DocumentSort) expand(branches []sortBranch, best []any, found bool) (bool, error) {
	first := -1
	var array *types.Array
	for i, branch := range branches {
		resolved, err := resolveSortBranch(branch)
		if err != nil {
			return false, err
		}
		// Collate each leaf once before comparing candidates. Completed branches
		// are reused when another path expands a nested array.
		if resolved.done && !branch.done && s.transform != nil {
			resolved.value = s.transform.Key(resolved.value)
		}
		branches[i] = resolved
		if resolved.done {
			continue
		}

		candidate := resolved.value.(*types.Array)
		if array != nil && (candidate != array || !slices.Equal(
			s.fields[first].path[:len(s.fields[first].path)-len(branches[first].path)],
			s.fields[i].path[:len(s.fields[i].path)-len(resolved.path)],
		)) {
			return false, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
				"cannot sort with keys that are parallel arrays")
		}
		if array == nil {
			array, first = candidate, i
		}
	}

	if array == nil {
		if found {
			for i, field := range s.fields {
				switch types.CompareSortKeys(branches[i].value, best[i], field.order) {
				case types.Greater:
					return true, nil
				case types.Less:
					found = false
				}
				if !found {
					break
				}
			}
		}
		if !found {
			for i, branch := range branches {
				best[i] = branch.value
			}
		}
		return true, nil
	}

	children := make([]sortBranch, len(branches))
	for i := range max(1, array.Len()) {
		copy(children, branches)
		var element any
		if array.Len() > 0 {
			element = must.NotFail(array.Get(i))
		}
		for j, branch := range children {
			if branch.done {
				continue
			}
			switch {
			case len(branch.path) == 0:
				// A terminal array contributes its elements verbatim. An
				// empty one uses the special nil key (before BSON null).
				children[j] = sortBranch{value: s.transform.Key(element), done: true}
			default:
				if doc, ok := element.(*types.Document); ok {
					children[j].value = doc
				} else {
					children[j] = sortBranch{value: types.Null, done: true}
				}
			}
		}
		var err error
		found, err = s.expand(children, best, found)
		if err != nil {
			return false, err
		}
	}
	return found, nil
}

func resolveSortBranch(branch sortBranch) (sortBranch, error) {
	for !branch.done {
		switch v := branch.value.(type) {
		case *types.Array:
			if len(branch.path) == 0 {
				return branch, nil
			}
			component := branch.path[0]
			index, err := strconv.Atoi(component)
			if err != nil || strconv.Itoa(index) != component || index < 0 || index >= v.Len() {
				return branch, nil
			}
			for i := range v.Len() {
				if child, ok := must.NotFail(v.Get(i)).(*types.Document); ok && child.Has(component) {
					return sortBranch{}, handlererrors.NewCommandErrorMsg(16746,
						fmt.Sprintf("Ambiguous field name found in array: %q", component))
				}
			}
			branch.value = must.NotFail(v.Get(index))
			branch.path = branch.path[1:]
			branch.done = len(branch.path) == 0
		default:
			if len(branch.path) == 0 {
				branch.done = true
			} else if doc, ok := v.(*types.Document); ok && doc.Has(branch.path[0]) {
				branch.value = must.NotFail(doc.Get(branch.path[0]))
				branch.path = branch.path[1:]
			} else {
				return sortBranch{value: types.Null, done: true}, nil
			}
		}
	}
	return branch, nil
}
