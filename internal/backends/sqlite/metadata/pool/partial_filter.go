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

package pool

import (
	"database/sql/driver"
	"errors"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// PartialIndexFilter evaluates a BSON partial index predicate. Keep the SQL
// function name used in existing time-series TTL index definitions.
const PartialIndexFilter = "ferret_timeseries_ttl_filter"

// CollatedPartialIndexFilter uses the unique key locale for membership comparisons.
const CollatedPartialIndexFilter = "ferret_collated_partial_filter_v1"

func partialIndexFilter(args ...driver.Value) (driver.Value, error) {
	document, validDocument := args[0].(string)
	filter, validFilter := args[1].(string)
	if !validDocument || !validFilter {
		return nil, errors.New("partial index filter requires two SJSON documents")
	}
	doc, err := sjson.Unmarshal([]byte(document))
	if err != nil {
		return nil, err
	}
	predicate, err := sjson.Unmarshal([]byte(filter))
	if err != nil {
		return nil, err
	}
	var matches bool
	if len(args) == 3 && common.FilterUsesStringComparison(predicate) {
		raw, ok := args[2].(string)
		if !ok {
			return nil, errors.New("missing partial index collation")
		}
		c, parseErr := IndexCollator(raw)
		if parseErr != nil {
			return nil, parseErr
		}
		matches, err = matchCollatedFilter(doc, predicate, collationTransform(c))
	} else {
		matches, err = common.FilterDocument(doc, predicate)
	}
	if err != nil {
		return nil, err
	}
	if matches {
		return int64(1), nil
	}
	return int64(0), nil
}

// Evaluate logical branches independently so a geometry or type predicate
// can inspect the original value even when another branch compares strings.
func matchCollatedFilter(doc, filter *types.Document, transform func(any) any) (bool, error) {
	for _, field := range filter.Keys() {
		value := must.NotFail(filter.Get(field))
		if field == "$and" || field == "$or" {
			clauses, ok := value.(*types.Array)
			if !ok {
				return false, errors.New("invalid partial index clauses")
			}
			matched := field == "$and"
			for i := 0; i < clauses.Len(); i++ {
				clause, ok := must.NotFail(clauses.Get(i)).(*types.Document)
				if !ok {
					return false, errors.New("invalid partial index clause")
				}
				ok, err := matchCollatedFilter(doc, clause, transform)
				if err != nil {
					return false, err
				}
				if ok != matched {
					matched = ok
					break
				}
			}
			if !matched {
				return false, nil
			}
			continue
		}
		match := func(operand any) (bool, error) {
			term := must.NotFail(types.NewDocument(field, operand))
			if !common.FilterUsesStringComparison(term) {
				return common.FilterDocument(doc, term)
			}
			// Copy only the referenced root. The filter belongs to this invocation.
			root, _, _ := strings.Cut(field, ".")
			projection := types.MakeDocument(1)
			if v, err := doc.Get(root); err == nil {
				projection.Set(root, v)
			}
			return common.FilterDocument(transform(projection.DeepCopy()).(*types.Document), transform(term).(*types.Document))
		}
		if ops, ok := value.(*types.Document); ok && strings.HasPrefix(ops.Command(), "$") {
			for _, op := range ops.Keys() {
				ok, err := match(must.NotFail(types.NewDocument(op, must.NotFail(ops.Get(op)))))
				if err != nil || !ok {
					return false, err
				}
			}
		} else if ok, err := match(value); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}
