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

package accumulators

import (
	"cmp"
	"container/heap"
	"context"
	"errors"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/sortutil"
)

type rankSelection struct {
	window     *windowInputs
	name       string
	output, n  any
	multiple   bool
	groupCount bool
	bottom     bool
	sliding    bool
	sort       *common.DocumentSort
}

func newRankSelection(name string) newAccumulatorFunc {
	return func(args ...any) (Accumulator, error) {
		if len(args) != 1 {
			return nil, rankSelectionError(name, "requires one object argument")
		}
		return parseRankSelection(name, args[0], false)
	}
}

func parseRankSelection(name string, value any, window bool) (*rankSelection, error) {
	multiple := name == "$topN" || name == "$bottomN"
	spec, ok := value.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(5788001, "specification must be an object", name)
	}
	var n, output any
	var sortBy *types.Document
	iter := spec.Iterator()
	defer iter.Close()
	for range spec.Len() {
		key, arg, err := iter.Next()
		if err != nil {
			return nil, err
		}
		switch {
		case key == "output":
			output = arg
		case key == "n" && multiple:
			n = arg
		case key == "sortBy":
			pattern, ok := arg.(*types.Document)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(10065, "'sortBy' must be an object", name)
			}
			// MongoDB windows use the first sort pattern, groups the last.
			if !window || sortBy == nil {
				sortBy = pattern
			}
		default:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(5788002, "Unknown argument: "+key, name)
		}
	}
	if multiple && n == nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(5788003, "Missing value for 'n'", name)
	}
	if output == nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(5788004, "Missing value for 'output'", name)
	}
	if sortBy == nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(5788005, "Missing value for 'sortBy'", name)
	}
	if sortBy.Has("$natural") {
		return nil, rankSelectionError(name, "'sortBy' must be a sort specification")
	}
	if sortBy.Len() == 0 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrRankSelectionEmptySort,
			"Value for 'sortBy' must be a non-empty object", name)
	}
	sort, err := common.NewDocumentSort(sortBy)
	if err != nil {
		return nil, err
	}

	return &rankSelection{name: name, output: output, n: n, multiple: multiple,
		bottom: name == "$bottom" || name == "$bottomN", sort: sort}, nil
}

func rankSelectionError(name, message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, name+" "+message, name)
}

// NewWindowRankSelection binds the constant window size once at parse time.
func NewWindowRankSelection(name string, value any) (*rankSelection, error) {
	rank, err := parseRankSelection(name, value, true)
	if err != nil {
		return nil, err
	}
	if rank.multiple {
		raw, err := operators.EvaluateWithoutInput(rank.n, nil)
		if err != nil {
			return nil, err
		}
		rank.n, err = operators.ArraySelectionCount(name, raw)
		if err != nil {
			return nil, err
		}
	}
	return rank, nil
}

// SetSliding selects the tie rule for windows that can evict rows.
func (r *rankSelection) SetSliding(sliding bool) {
	r.sliding = sliding
}

func (r *rankSelection) accumulateContext(ctx context.Context, iter types.DocumentsIterator, group *types.Document) (any, error) {
	defer iter.Close()
	n := int64(1)
	if r.multiple {
		if group == nil {
			group = types.MakeDocument(0)
		}
		raw, err := operators.EvaluateExpressionContext(ctx, r.n, group)
		if err != nil {
			return nil, err
		}
		n, err = selectionCount(r.name, raw, r.groupCount)
		if err != nil {
			return nil, err
		}
	}

	sort := r.sort.WithCollation(aggregations.ReadCollation(ctx))
	h := ranksHeap{sort: sort, bottom: r.bottom}
	for order := int64(0); ; order++ {
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return nil, err
		}

		value, err := r.window.next(ctx, r.output, doc)
		if err != nil {
			return nil, err
		}
		if value == nil {
			value = types.Null
		}
		key, err := sort.Key(doc)
		if err != nil {
			return nil, err
		}
		entry := rankedValue{key: key, value: value, order: order}
		if int64(h.Len()) < n {
			heap.Push(&h, entry)
		} else if h.admits(entry, r.sliding) {
			h.values[0] = entry
			heap.Fix(&h, 0)
		}
	}
	ordered, err := sortutil.StableSortContext(ctx, h.values, h.compareValues)
	if err != nil {
		return nil, err
	}
	if !r.multiple {
		if h.Len() == 0 {
			return types.Null, nil
		}
		return h.values[0].value, nil
	}
	result := types.MakeArray(h.Len())
	for _, entry := range ordered {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result.Append(entry.value)
	}
	return result, nil
}

type rankedValue struct {
	key   []any
	value any
	order int64
}

// ranksHeap keeps the least useful retained result at its root.
type ranksHeap struct {
	values []rankedValue
	sort   *common.DocumentSort
	bottom bool
}

func (h *ranksHeap) compareValues(a, b rankedValue) int {
	if order := h.sort.Compare(a.key, b.key); order != 0 {
		return order
	}
	return cmp.Compare(a.order, b.order)
}

// A growing accumulator admits only strictly better keys once full.
// A sliding frame selects from all rows, including later ties at the bottom.
func (h *ranksHeap) admits(entry rankedValue, sliding bool) bool {
	order := h.sort.Compare(entry.key, h.values[0].key)
	if h.bottom {
		return order > 0 || sliding && order == 0
	}
	return order < 0
}

func (h *ranksHeap) Len() int { return len(h.values) }
func (h *ranksHeap) Less(i, j int) bool {
	// Evict the first retained row for bottom and the last for top.
	order := h.compareValues(h.values[i], h.values[j])
	if h.bottom {
		return order < 0
	}
	return order > 0
}
func (h *ranksHeap) Swap(i, j int) { h.values[i], h.values[j] = h.values[j], h.values[i] }
func (h *ranksHeap) Push(x any)    { h.values = append(h.values, x.(rankedValue)) }
func (h *ranksHeap) Pop() any {
	index := len(h.values) - 1
	result := h.values[index]
	h.values[index] = rankedValue{}
	h.values = h.values[:index]
	return result
}
